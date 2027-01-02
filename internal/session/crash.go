package session

import (
	"cmp"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/code"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

var le = binary.LittleEndian

// Crash is a thread of the program that crashed. It waits until it's told to
// go on or to die.
type Crash struct {
	Signal   syscall.Signal
	Calls    []Place // the program's own functions, innermost first
	Library  string  // the library function that it was in, if it was in one
	Overflow bool    // the stack is full
	Hopeless string  // why it can't go on, whatever is saved

	raw    *agent.Crash
	calls  []call
	middle []*function // of the calls between them
	free   int         // how many of calls can be given up
	why    error       // why not more
}

// Place is a function of the program and a line in it.
type Place struct {
	Func string
	File string // "" if the debug information doesn't say
	Line int
}

// call is one that hasn't returned.
type call struct {
	agent.Frame
	fn *function // nil in a library
}

// function is code of the program.
type function struct {
	in       *module
	name     string
	source   string
	at       uint64 // where it's called
	from, to uint64
	patched  bool // hotcraft loaded this code
	old      bool // and replaced it since
	entered  bool // by calls that began in old code
	file     *obj.File
	atom     *obj.Atom
	code     *code.Func
	debug    *layout.Code // nil if there is no debug information
}

func inner(f agent.Frame) uint64 {
	if f.Exact {
		return f.PC
	}
	return f.PC - 1 // a call can be a function's last instruction
}

// functions finds the code at some addresses, which are sorted.
func (s *Session) functions(pcs []uint64) map[uint64]*function {
	out := map[uint64]*function{}
	add := func(f function) {
		var fn *function
		i, _ := slices.BinarySearch(pcs, f.from)
		for ; i < len(pcs) && pcs[i] < f.to; i++ {
			if out[pcs[i]] != nil {
				continue
			}
			if fn == nil {
				fn = &f
				s.study(fn)
			}
			out[pcs[i]] = fn
		}
	}
	for at, r := range s.replaced {
		if o := r.in.prog.Objects[r.source]; o == nil || o.Defs[r.name] == nil {
			r.source = "" // the function may be in another file now
		}
		if s.added(r.live.at) {
			add(function{in: r.in, name: r.name, source: r.source, at: at, from: r.live.at, to: r.live.to, patched: true, old: s.resumes[at] != nil, entered: r.entered()})
		}
		for _, o := range r.old {
			add(function{in: r.in, name: r.name, source: r.source, at: at, from: o.at, to: o.to, old: true})
		}
		for _, v := range r.moved {
			add(function{in: r.in, name: r.name, source: r.source, at: at, from: v.at, to: v.to, old: true})
		}
	}
	for _, f := range s.resumes {
		add(*f)
	}
	for _, m := range s.modules() {
		known := func(source string, t map[string]*link.Known) {
			for n, k := range t {
				add(function{in: m, name: n, source: source, at: k.Addr, from: k.Addr, to: k.Addr + k.Size, patched: s.added(k.Addr), old: s.replaced[k.Addr].jumps(k.Addr)})
			}
		}
		for src, t := range m.prog.Locals {
			known(src, t)
		}
		known("", m.prog.Globals)
	}
	return out
}

// study finds the object that a function is from and reads its code.
func (s *Session) study(f *function) {
	if f.source == "" {
		for src, o := range f.in.prog.Objects {
			if d := o.Defs[f.name]; d != nil && d.Global && d.Atom != nil && d.Atom.Kind == obj.Text && d.Off == 0 && (f.source == "" || src < f.source) {
				f.source = src
			}
		}
	}
	if f.old {
		return
	}
	if o := f.in.prog.Objects[f.source]; o != nil {
		if d := o.Defs[f.name]; d != nil && d.Atom != nil && d.Off == 0 {
			f.file, f.atom = o, d.Atom
		}
	}
	if b, err := s.Conn.Read(f.from, f.to-f.from); err == nil {
		if g := s.gates.at[f.from]; g != nil && g.set {
			copy(b[g.at-f.from:], g.was)
		}
		if runtime.GOARCH == "amd64" && f.atom != nil {
			entry.Heal(b, f.atom.Data)
		}
		f.code, _ = code.Read(runtime.GOARCH, b, func(ret uint64, this bool) bool { return onlyReads(s.callee(f, f.from+ret), this) })
	}
}

// Crashed returns a crash that hasn't been seen, or nil.
func (s *Session) Crashed() *Crash {
	if s.Conn == nil {
		return nil
	}
	if len(s.early) > 0 {
		c := s.early[0]
		s.early = s.early[1:]
		return c
	}
	raw := s.Conn.Crashed()
	if raw == nil {
		return nil // if the agent is gone, so is the program
	}
	return s.describe(crashedIn{raw: raw})
}

// LetEnd has threads not wait for hotcraft: those that crashed, and one in
// hotcraft_frame().
func (s *Session) LetEnd() {
	if s.Conn == nil {
		return
	}
	for _, c := range s.early {
		s.Drop(c)
	}
	s.early = nil
	for c := s.Conn.Crashed(); c != nil; c = s.Conn.Crashed() {
		s.Conn.Drop(c)
	}
	s.release()
}

// Early returns how many threads crashed while the last patch was prepared.
// Crashed returns them first.
func (s *Session) Early() int { return len(s.early) }

// crashedIn is a crash with the functions that were known when it happened, if
// a patch has replaced some since.
type crashedIn struct {
	raw *agent.Crash
	was map[uint64]*function
}

// places returns where the calls of a thread that crashed are.
func places(raw *agent.Crash) (pcs []uint64) {
	for _, f := range raw.Frames {
		pcs = append(pcs, inner(f))
	}
	for _, pc := range raw.Middle {
		pcs = append(pcs, pc-1)
	}
	slices.Sort(pcs)
	return slices.Compact(pcs)
}

// describe says where a thread crashed, by the code that the program has now.
func (s *Session) describe(in crashedIn) *Crash {
	raw := in.raw
	err := s.learnFor()
	unknown := s.cut(err) // there is less to say then
	s.names = map[uint64]string{}
	for _, m := range s.modules() {
		for n, k := range m.prog.Globals {
			s.names[k.Addr] = n
		}
	}
	c := &Crash{Signal: raw.Signal, raw: raw}
	fns := s.functions(places(raw))
	for pc, f := range in.was {
		if f.atom == nil {
			s.study(f)
		}
		fns[pc] = f
	}
	for _, f := range raw.Frames {
		c.calls = append(c.calls, call{f, fns[inner(f)]})
	}
	for _, pc := range raw.Middle {
		c.middle = append(c.middle, fns[pc-1])
	}
	// A null pointer is far from the stack.
	if at := raw.Regs[agent.SP]; raw.Signal == syscall.SIGSEGV || raw.Signal == syscall.SIGBUS {
		top := at + 64<<10
		if len(c.calls) > 1 {
			top = max(top, c.calls[1].SP)
		}
		c.Overflow = raw.Addr >= at-64<<10 && raw.Addr < top
	}
	d := &finder{s: s}
	defer d.close()
	for _, f := range c.calls {
		if f.fn != nil && f.fn.debug == nil {
			if p, ok := d.find(f.fn, inner(f.Frame)); ok {
				f.fn.debug = &p
			}
		}
	}
	c.free, c.why = s.abandon(c)
	if !slices.ContainsFunc(c.calls[:c.free], func(f call) bool { return f.fn != nil && again(f.fn) == nil }) {
		first := slices.IndexFunc(c.calls, func(f call) bool { return f.fn != nil })
		switch {
		case first >= 0 && first < c.free:
			c.Hopeless = again(c.calls[first].fn).Error()
		case c.why != nil:
			c.Hopeless = c.why.Error()
		default:
			c.Hopeless = "it wasn't in a function of the program, or its stack is damaged"
		}
	}
	if i := slices.IndexFunc(c.calls, func(f call) bool { return f.fn == nil && loader.MatchString(f.Name) }); i >= 0 && c.Hopeless == "" {
		c.Hopeless = fmt.Sprintf("it was called by %s, which holds a lock that hcc needs too", c.calls[i].Name)
	}
	if !unknown || len(c.calls) > 0 && c.calls[0].fn != nil { // or it could be a static function
		s.place(c, d)
	}
	if s.stopped == nil {
		s.stopped = map[*Crash]bool{}
	}
	if c.Hopeless == "" {
		s.stopped[c] = true
	}
	return c
}

// place fills in what is shown to the user.
func (s *Session) place(c *Crash, d *finder) {
	var names []string
	for i, f := range c.calls {
		if f.fn == nil {
			if len(names) == 0 {
				c.Library = f.Name
			}
			continue
		}
		if i > 0 && len(names) == 0 {
			if n := s.callee(f.fn, f.PC); n != "" {
				c.Library = n
			}
		}
		if i > 0 && c.calls[i-1].fn == f.fn || len(names) > 0 && library.MatchString(bare(f.fn.name)) {
			continue
		}
		p, _ := d.find(f.fn, inner(f.Frame))
		names = append(names, f.fn.name)
		c.Calls = append(c.Calls, Place{File: p.File, Line: p.Line})
		if len(names) == 8 || bare(f.fn.name) == "main" {
			break
		}
	}
	switch c.Library {
	case "":
	case "?":
		c.Library = "a library"
	default:
		names = append(names, symbol(c.Library))
	}
	names = demangle(names)
	for i := range c.Calls {
		c.Calls[i].Func = names[i]
	}
	if len(names) > len(c.Calls) {
		c.Library = names[len(names)-1]
	}
}

// finder finds the debug information of functions.
type finder struct {
	s       *Session
	open    []*elf.File
	modules map[*module]*dwarf.Data
	files   map[compiledIn]lines
}

type compiledIn struct {
	*part
	patched bool
}

// lines has where the debug information of an object file has its functions.
type lines map[string]struct {
	data *dwarf.Data
	at   uint64
}

// read adds the functions of an object file that it is meant for.
func (o lines) read(f *keptFile, name func(string) string, mine func(string) bool) {
	b := f.read()
	if b == nil {
		return
	}
	data, at, _ := layout.Debug(b)
	for n, pc := range at {
		if l := o[name(n)]; data != nil && mine(n) {
			l.data, l.at = data, pc
			o[name(n)] = l
		}
	}
}

func (d *finder) close() {
	for _, f := range d.open {
		f.Close()
	}
}

func (d *finder) module(m *module) *dwarf.Data {
	if data, ok := d.modules[m]; ok {
		return data
	}
	var data *dwarf.Data
	if path, err := d.s.file(m); err == nil {
		if e, err := elf.Open(path); err == nil {
			d.open = append(d.open, e)
			data, _ = e.DWARF()
		}
	}
	if d.modules == nil {
		d.modules = map[*module]*dwarf.Data{}
	}
	d.modules[m] = data
	return data
}

func (d *finder) find(f *function, pc uint64) (layout.Code, bool) {
	if f.old && (f.from != f.at || f.patched) {
		return layout.Code{}, false // the object file has newer code
	}
	if runtime.GOOS == "linux" && (!f.patched && f.from == f.at || f.patched && f.built()) {
		data := d.module(f.in)
		if data == nil {
			return layout.Code{}, false
		}
		return layout.Find(data, runtime.GOARCH, f.at+pc-f.from-f.in.at.Slide)
	}
	o := d.object(f)
	at, ok := o[f.name]
	if !ok {
		return layout.Code{}, false
	}
	return layout.Find(at.data, runtime.GOARCH, at.at+pc-f.from)
}

// built reports whether its source has the code of the build. After a restart
// that took changes along, some of it can be in a new place.
func (f *function) built() bool {
	p := f.in.parts[f.source]
	return p != nil && f.in.prog.Objects[f.source] == p.built
}

// object opens the object file that a function came from.
func (d *finder) object(f *function) lines {
	p := f.in.parts[f.source]
	key := compiledIn{p, f.patched}
	if o, ok := d.files[key]; ok || p == nil {
		return o
	}
	o := lines{}
	kept, name := p.debug, f.in.prog.Objects[f.source].Current
	if !f.patched || f.built() {
		b, _ := os.ReadFile(cmp.Or(p.unit.Product, p.unit.Object()))
		kept, name = &keptFile{b: b}, func(n string) string { return n }
	}
	o.read(kept, name, func(n string) bool { return kept.parts[n] == nil })
	if kept != nil {
		for _, one := range kept.all() {
			o.read(one, name, func(n string) bool { return kept.parts[n] == one })
		}
	}
	if d.files == nil {
		d.files = map[compiledIn]lines{}
	}
	d.files[key] = o
	return o
}

// callee returns the name of what a function of the program called, by the
// address it returns to, or "".
func (s *Session) callee(f *function, ret uint64) string {
	if f.patched {
		if f.atom == nil {
			return ""
		}
		for _, r := range f.atom.Relocs {
			if f.from+r.Off == ret-4 {
				return bare(r.Sym.Name)
			}
		}
		return ""
	}
	b, err := s.Conn.Read(ret-8, 8)
	if err != nil {
		return ""
	}
	at, slot, ok := code.Called(runtime.GOARCH, b, ret)
	if ok && !slot {
		if n := s.names[at]; n != "" {
			return bare(n)
		}
		if b, err = s.Conn.Read(at, 16); err != nil {
			return ""
		}
		at, ok = code.Through(runtime.GOARCH, b, at)
	}
	if !ok {
		return ""
	}
	for _, m := range s.modules() {
		if at >= m.at.From && at < m.at.To {
			return m.im.Slots[at-m.at.Slide]
		}
	}
	return ""
}

// bare drops the underscore that macOS puts before every symbol.
func bare(name string) string {
	if runtime.GOOS == "darwin" {
		return strings.TrimPrefix(name, "_")
	}
	return name
}

// abandon counts the innermost calls that can end without returning. Nothing
// cleans up after them: a lock would stay taken, and objects on the stack
// would be gone without a destructor.
func (s *Session) abandon(c *Crash) (int, error) {
	if end := c.calls; len(end) == 0 || end[len(end)-1].fn == nil && end[len(end)-1].Name == "" {
		// After a restart with changes, nobody can look past what calls these.
		if i := slices.IndexFunc(end, func(f call) bool { return f.fn != nil && obj.IsStartup(f.fn.name) }); i >= 0 {
			return 0, again(end[i].fn)
		}
		return 0, errDamaged
	} else if len(end) == 1 && end[0].fn != nil {
		return 0, unknownCaller(end[0].fn)
	}
	for i, f := range c.calls {
		if i > 0 && f.Exact {
			return i, errors.New("it was in a signal handler")
		}
		if i == c.raw.Inner {
			if err := s.middle(c); err != nil {
				return i, err
			}
		}
		if f.fn == nil {
			if allocator.MatchString(f.Name) {
				return i, damaged(f.Name)
			}
			continue
		}
		if i > 0 && c.calls[i-1].fn == nil {
			name := s.callee(f.fn, f.PC)
			if name == "" || runtime.GOOS == "darwin" && !harmless(name) {
				name = c.calls[i-1].Name
			}
			if name == "?" {
				name = "a library"
			}
			if allocator.MatchString(name) { // it went on in a hidden function
				return i, damaged(name)
			}
			if !harmless(name) {
				return i, fmt.Errorf("it was in %s, which may hold a lock", demangle([]string{symbol(name)})[0])
			}
		}
		if why := s.holds(f.fn); why != "" {
			return i, errors.New(why)
		}
	}
	return len(c.calls), nil
}

func damaged(name string) error {
	return fmt.Errorf("%s crashed, so the heap is damaged", strings.TrimPrefix(demangle([]string{symbol(name)})[0], "__libc_"))
}

// middle checks the calls between the innermost and the outermost ones.
func (s *Session) middle(c *Crash) error {
	if c.raw.Middle == nil {
		return errors.New("too many different functions are on the stack")
	}
	for _, fn := range c.middle {
		if fn == nil {
			return errors.New("libraries are in the middle of the calls")
		} else if why := s.holds(fn); why != "" {
			return errors.New(why)
		}
	}
	return nil
}

// holds says what would be left behind if a call of the function never
// returned, or "".
func (s *Session) holds(f *function) string {
	name := func() string { return demangle([]string{f.name})[0] }
	if f.old {
		return name() + " was replaced while it ran"
	}
	if f.atom == nil {
		return "hcc doesn't know the source of " + name()
	}
	if f.in.prog.Optimised[f.source] || f.atom.Fitted {
		return name() + " is optimised, so hcc can't tell what it would leave behind"
	}
	for _, r := range f.atom.Relocs {
		n := bare(r.Sym.Name)
		switch {
		case unlocks.MatchString(n):
			return fmt.Sprintf("%s may hold a lock (it calls %s)", name(), demangle([]string{r.Sym.Name})[0])
		case destructor.MatchString(n) && !trivial(f.file, r.Sym, 0):
			return fmt.Sprintf("%s has an object that must be destroyed (it calls %s)", name(), demangle([]string{r.Sym.Name})[0])
		}
	}
	guards, all := f.file.Guards(f.atom)
	if !all {
		return name() + " may have been creating a static variable"
	}
	for _, g := range guards {
		t := f.in.prog.Locals[f.source]
		if g.Global {
			t = f.in.prog.Globals
		}
		if _, busy := s.guard(f.in, t[g.Name]); busy {
			return fmt.Sprintf("%s was just creating a static variable", name())
		}
	}
	return ""
}

// again says why a function can't be run again whatever its arguments are, or
// nil.
func again(f *function) error {
	if n := bare(f.name); n == "main" || obj.IsStartup(f.name) {
		return errors.New("main and what runs before it can't start over")
	}
	return nil
}

// Way is how a crashed thread goes on.
type Way struct {
	Func string
	Left bool // the function isn't run again, but ends

	crash   *Crash
	regs    []uint64
	vec     [32]uint64
	catches int // to end first
}

var errDamaged = errors.New("its stack is damaged")
var errArguments = errors.New("its arguments may have changed since it was called")

func unknownCaller(f *function) error {
	return fmt.Errorf("nobody knows what called %s", demangle([]string{f.name})[0])
}

// Plan says how a thread can go on after a save. The function that the save
// changed runs again: the innermost one if there are more. If the stack is
// full it's the outermost, to have all of it back. A function that doesn't
// have its arguments any more ends instead, if it returns nothing.
func (s *Session) Plan(c *Crash, r *Result) (*Way, error) {
	var changed []uint64
	if r != nil {
		changed = r.funcs
	}
	i := c.pick(func(f *function) bool { return slices.Contains(changed, f.at) })
	direct := i >= 0
	if !direct {
		i = c.pick(func(f *function) bool { return !library.MatchString(bare(f.name)) && again(f) == nil })
	}
	if i < 0 {
		return nil, errors.New("no function on its stack can run again")
	}
	if n, name := c.outdated(s.resumes); r != nil && n >= 0 && (n <= i || !direct && slices.Contains(r.Begun, name)) {
		return nil, fmt.Errorf("%s is a coroutine that goes on in its old code", name)
	}
	w, err := s.rerun(c, i)
	if errors.Is(err, errArguments) {
		if l, lerr := s.leave(c, i, false); lerr == nil {
			return l, nil
		}
	}
	return w, err
}

// outdated finds the innermost call of a coroutine that has new code, but not for this one.
func (c *Crash) outdated(resumes map[uint64]*function) (int, string) {
	n := slices.IndexFunc(c.calls, func(f call) bool { return f.fn != nil && resumes[f.fn.at] != nil })
	if n < 0 {
		return n, ""
	}
	of, _ := obj.Coroutine(c.calls[n].fn.name)
	return n, demangle([]string{obj.Begins(of)})[0]
}

func (c *Crash) pick(want func(*function) bool) int {
	found := -1
	for i, f := range c.calls {
		if f.fn != nil && want(f.fn) && (found < 0 || c.Overflow && f.fn == c.calls[found].fn) {
			found = i
		}
	}
	return found
}

// Skip plans to leave the innermost function without running it again. It
// returns 0 to its caller.
func (s *Session) Skip(c *Crash) (*Way, error) {
	i := c.pick(func(f *function) bool { return !library.MatchString(bare(f.name)) })
	if i < 0 {
		return nil, errors.New("no function on its stack can be left")
	}
	return s.leave(c, i, true)
}

// unwind returns the registers as they are for the caller of call i, and the
// stack pointer at the start of the call.
func (s *Session) unwind(c *Crash, i int) (*Way, uint64, error) {
	if i >= c.free {
		return nil, 0, c.why
	}
	f := c.calls[i]
	if err := again(f.fn); err != nil {
		return nil, 0, err
	}
	w := &Way{Func: demangle([]string{f.fn.name})[0], crash: c}
	if i+1 >= len(c.calls) || i+1 == c.raw.Inner && len(c.calls) > c.raw.Inner {
		return nil, 0, unknownCaller(f.fn)
	}
	var err error
	if w.catches, err = s.catches(c, i); err != nil {
		return nil, 0, err
	}
	up := c.calls[i+1]
	w.regs = slices.Clone(c.raw.Regs)
	start := up.SP
	if runtime.GOARCH == "amd64" {
		for j, r := range []int{11, 10, 4, 5, 6, 7} { // rbx, rbp, r12 to r15
			w.regs[r] = up.Saved[j]
		}
		w.regs[17] = 0x202 // flags
		start -= 8
		if start%8 != 0 {
			return nil, 0, errDamaged
		}
	} else {
		copy(w.regs[19:30], up.Saved[:11])
		for j := range 8 {
			w.vec[(8+j)*2] = up.Saved[11+j]
		}
		w.regs[33] &^= 3 << 10 // how it got here
	}
	return w, start, nil
}

func (s *Session) rerun(c *Crash, i int) (*Way, error) {
	w, start, err := s.unwind(c, i)
	if err != nil {
		return nil, err
	}
	f := c.calls[i].fn
	switch pc := c.calls[i].PC; {
	case f.code == nil:
		return nil, fmt.Errorf("the code of %s is unusual", w.Func)
	case c.calls[i].Exact && pc < f.from+f.code.End, f.debug == nil, f.debug.Copies, f.code.Lost(), f.entered:
		return nil, errArguments
	}
	now := f.code
	if r := s.replaced[f.at]; r != nil && r.live.at != f.from {
		b, err := s.Conn.Read(r.live.at, r.live.to-r.live.at)
		if err != nil {
			return nil, err
		}
		if now, err = code.Read(runtime.GOARCH, b, nil); err != nil || !now.Fits(f.code) {
			return nil, fmt.Errorf("%s has other parameters now", w.Func)
		}
	}
	if runtime.GOARCH == "amd64" && start%16 != 8 && now.Aligned {
		return nil, errDamaged
	}
	for reg, at := range f.code.Saved {
		if f.code.Used[reg] == 0 {
			continue
		}
		b, err := s.Conn.Read(start+uint64(at.Off), uint64(at.Size))
		if err != nil {
			return nil, err
		}
		b = append(b, make([]byte, 16-len(b))...)
		if reg >= code.Vec {
			n := (reg - code.Vec) * 2
			w.vec[n], w.vec[n+1] = le.Uint64(b), le.Uint64(b[8:])
		} else {
			w.regs[register(reg)] = le.Uint64(b)
		}
	}
	w.regs[agent.PC], w.regs[agent.SP] = f.at, start
	if runtime.GOARCH == "arm64" {
		w.regs[30] = c.calls[i+1].PC
	}
	return w, nil
}

// leave plans to go on in the caller of call i.
func (s *Session) leave(c *Crash, i int, any bool) (*Way, error) {
	w, _, err := s.unwind(c, i)
	if err != nil {
		return nil, err
	}
	w.Left = true
	p := c.calls[i].fn.debug
	switch {
	case special.MatchString(bare(c.calls[i].fn.name)):
		return nil, fmt.Errorf("%s would leave an object half done", w.Func)
	case p != nil && (p.Returns == layout.Nothing || any && p.Returns == layout.Scalar):
	default:
		return nil, fmt.Errorf("the caller of %s needs its result", w.Func)
	}
	for _, r := range []int{0, 1, 2} {
		w.regs[register(r)] = 0
	}
	w.regs[agent.PC], w.regs[agent.SP] = c.calls[i+1].PC, c.calls[i+1].SP
	return w, nil
}

// special matches constructors and destructors.
var special = regexp.MustCompile(`^_ZN.*[CD]\d[EIB]`)

// register returns where a register is among those of the agent.
func register(n int) int {
	if runtime.GOARCH == "arm64" {
		return n
	}
	return [16]int{13, 14, 12, 11, 15, 10, 9, 8, 0, 1, 2, 3, 4, 5, 6, 7}[n]
}

// GoOn lets the thread go on as planned.
func (s *Session) GoOn(w *Way) error {
	delete(s.stopped, w.crash)
	return s.Conn.Resume(w.crash.raw, w.regs, w.vec, w.catches)
}

// Drop lets the thread die of its signal, and the program with it.
func (s *Session) Drop(c *Crash) {
	delete(s.stopped, c)
	s.Conn.Drop(c.raw)
}
