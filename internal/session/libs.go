package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

type module struct {
	path  string
	built time.Time
	im    *image.Image
	prog  *link.Program
	parts map[string]*part // by source file
	at    agent.Image
	rooms rooms
	fresh bool            // loaded just now, with the code of its build
	lacks bool            // some of its files are newer than that
	uses  map[string]bool // nil until refersTo needs it
	armed uint64          // where its hotcraft_at_frame was set
	slid  uint64          // what slide added
	needs []uint64        // addresses that its latest patch uses, in any module
	saved time.Time       // the newest file that a patch was made from

	past  map[string]layout.Types // of files that it had something of once
	lone  map[string]*lone        // what no file has any more
	proof *proof
}

// part is a source file as a module has it.
type part struct {
	in    *module
	unit  *unit
	types layout.Types // what is live
	built *obj.File    // what the module was linked from
	debug *keptFile    // the object file that patches were made from last
	next  compiled     // what a save brings, with the module's numbers for lambdas
	used  bool         // the module has functions of it
	lost  bool         // but its unexported ones and its static variables can't be found
	other bool         // the module was built with other options
	blind bool         // and doesn't say what types it has of this one then

	declared *decl.View      // with the types, or nil if that isn't known
	restated map[string]bool // aliases that were declared in another way since the build
}

// took notes that the program has what a save brought.
func (p *part) took() {
	p.debug = p.next.debug
	if p.declared == nil {
		return
	}
	now := decl.Restated(p.declared, p.next.declared)
	maps.DeleteFunc(now, func(n string, is bool) bool { return !is })
	maps.Copy(now, p.restated)
	p.declared, p.restated = p.next.declared, now
}

// keptFile is an object file with its debug information, in a file of its own, as
// all together can be larger than the memory. That lasts as long as this does.
type keptFile struct {
	path string
	b    []byte

	whole *keptFile            // the file, if only parts of it were compiled since
	parts map[string]*keptFile // those, by function
}

var keptFiles atomic.Int64

// keepFile keeps a file that others may replace or delete.
func keepFile(from, dir string) *keptFile {
	w := &keptFile{path: filepath.Join(dir, fmt.Sprintf("kept-%d.o", keptFiles.Add(1)))}
	if os.Link(from, w.path) != nil {
		b, err := os.ReadFile(from)
		if err != nil {
			return nil
		}
		return &keptFile{b: b}
	}
	runtime.AddCleanup(w, func(path string) { os.Remove(path) }, w.path)
	return w
}

// all returns the object files of the parts.
func (w *keptFile) all() (out []*keptFile) {
	for _, f := range w.parts {
		if f != nil && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// read returns nil if it isn't known.
func (w *keptFile) read() []byte {
	if w == nil {
		return nil
	} else if w.whole != nil {
		return w.whole.read()
	} else if w.path == "" {
		return w.b
	}
	b, _ := os.ReadFile(w.path)
	runtime.KeepAlive(w)
	return b
}

const (
	history = 8         // results to keep of each source
	maxPast = 512 << 20 // what those between the build's and the latest may take together
)

// alone says why only the program itself can get a change, if that is so.
func alone(patches []*link.Patch, carried bool) string {
	switch {
	case carried:
		return "a struct changed, and only the program's own objects were carried over"
	case slices.ContainsFunc(patches, func(p *link.Patch) bool { return len(p.Recast) > 0 }):
		return "a function's parameters or result changed, and hcc only knows what calls it in the program itself"
	case len(moved(patches)) > 0:
		return "a constant changed, and hcc only knows what points to it in the program itself"
	}
	return ""
}

func newModule(path string, im *image.Image) *module {
	p := &link.Program{Globals: map[string]*link.Known{}, Locals: map[string]map[string]*link.Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{}, Unsure: map[string]*link.Unsure{}, Optimised: map[string]bool{}, Fresh: map[string]bool{}, Foreign: map[string]string{}, Rebuilt: map[string]*link.Rebuilt{}, ExecStack: im.ExecStack, JumpSize: 4}
	if runtime.GOARCH == "amd64" {
		p.JumpSize = 5
	}
	p.First, p.Sizeless = runtime.GOOS != "darwin", runtime.GOOS == "darwin"
	p.Exports = im.Library.Names["main"] || im.Library.Names["_main"]
	m := &module{path: path, im: im, prog: p, parts: map[string]*part{}, past: map[string]layout.Types{}, proof: &proof{im: im}}
	p.Read = func(addr, n uint64) []byte { return im.Code(addr-m.at.Slide, n) }
	return m
}

func (m *module) name() string { return filepath.Base(m.path) }

// need notes what the loader said about something that a patch uses.
func (m *module) need(at uint64, err error) (uint64, error) {
	if at != 0 && err == nil {
		m.needs = append(m.needs, at)
	}
	return at, err
}

// use notes that a patch uses something in another module.
func (m *module) use(s *Session, p *link.Program) {
	for _, o := range s.modules() {
		if o.prog == p {
			m.need(o.at.From, nil)
		}
	}
}

func (m *module) known(syms map[string]image.Sym) map[string]*link.Known {
	t := map[string]*link.Known{}
	for n, y := range syms {
		t[n] = &link.Known{Addr: y.Addr, Size: y.Size, TLS: y.TLS, Picks: y.Picks, Also: y.Also}
		if y.TLS && runtime.GOOS != "darwin" {
			t[n].Addr += m.prog.TLSBase
		}
	}
	return t
}

func (m *module) slide(by uint64) {
	m.slid += by
	move := func(t map[string]*link.Known) {
		for _, k := range t {
			if !k.TLS || runtime.GOOS == "darwin" {
				k.Addr += by
			}
		}
	}
	move(m.prog.Globals)
	for _, t := range m.prog.Locals {
		move(t)
	}
}

// fill adds files. built returns the result that the module was made from, or
// why it isn't known.
func (s *Session) fill(m *module, in []*member, built func(*unit) (compiled, string)) {
	was, is, whys := map[string]compiled{}, map[*member]compiled{}, map[*member]string{}
	for _, e := range in {
		c, why := built(e.of)
		m.parts[e.Source] = &part{in: m, unit: e.of, types: c.types, declared: c.declared, lost: e.locals == nil}
		if whys[e] = cmp.Or(e.unsure, why); c.file != nil {
			is[e] = c
		}
	}
	proofs := s.proofs(m, is)
	for _, e := range in {
		c, why := is[e], whys[e]
		if f := proofs[e]; f != nil && f.why != "" {
			p := m.parts[e.Source]
			if p.other, p.blind = true, f.mute; f.is != nil {
				p.types, p.declared = layout.After(c.types, f.is), nil
			}
			why = cmp.Or(why, f.why)
		}
		if why != "" {
			m.prog.Unsure[e.Source] = &link.Unsure{Why: why, File: c.file}
			continue
		}
		was[e.Source] = c
		t := m.known(e.locals)
		for n, y := range e.locals {
			if g, ok := m.im.Globals[n]; ok && g.Addr == y.Addr {
				delete(t, n)
			}
		}
		m.prog.Locals[e.Source] = t
	}
	for src, c := range was {
		m.prog.Promote(src, c.file)
	}
	for src, c := range was {
		p := m.parts[src]
		m.prog.Baseline(src, c.file)
		p.used = m.has(src, c.file)
		p.lost = p.lost && p.used && slices.ContainsFunc(c.file.Atoms, func(a *obj.Atom) bool {
			return a.Name() != "" && !a.Names[0].Global && !obj.IsStartup(a.Name()) && (a.Kind == obj.Data || a.Kind == obj.BSS || a.Kind == obj.Text)
		})
		m.prog.Optimised[src] = p.unit.Optimised() != ""
		m.prog.Partial[src] = p.lost || m.prog.Optimised[src]
		if p.used && m.prog.Optimised[src] {
			m.prog.Foreign[src] = s.differs(p, c)
		} else if p.unit.merged() {
			m.prog.Unsure[src] = &link.Unsure{Why: s.differs(p, c), File: c.file}
		}
		p.built = m.prog.Objects[src]
	}
	s.rebuild(m, was)
	for src := range was {
		if p := m.parts[src]; m.prog.Foreign[src] != "" {
			p.other = p.unit.Repeats()
			p.blind = p.other && m.im.Quiet()
		}
	}
	for _, e := range in {
		if src := e.Source; !m.prog.Library && was[src].file != nil && e.locals == nil && !m.parts[src].used && !m.prog.Partial[src] && m.prog.Shelve(src) {
			delete(m.parts, src)
		}
	}
}

// has leaves out the functions that any file can have.
func (m *module) has(src string, f *obj.File) bool {
	return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
		return a.Kind == obj.Text && slices.ContainsFunc(a.Names, func(n *obj.Sym) bool {
			if n.Global {
				return !n.Weak && m.prog.Globals[n.Name] != nil
			}
			return m.prog.Locals[src][n.Name] != nil
		})
	})
}

// part returns what a module has of a unit, or nil.
func (m *module) part(u *unit) *part {
	if p := m.parts[u.Source]; p != nil && p.unit == u {
		return p
	}
	return nil
}

func (s *Session) modules() []*module { return append([]*module{s.exe}, s.libs...) }

// parts leaves out files without a function in the program.
func (s *Session) parts() (out []*part) {
	for _, m := range s.modules() {
		for _, src := range slices.Sorted(maps.Keys(m.parts)) {
			if p := m.parts[src]; p.used {
				out = append(out, p)
			}
		}
	}
	return out
}

func mark(units []*unit, mods []*module) {
	for _, u := range units {
		u.used, u.lost = false, false
	}
	for _, m := range mods {
		for _, p := range m.parts {
			p.unit.used, p.unit.lost = p.unit.used || p.used, p.unit.lost || p.lost
		}
	}
}

func (m *module) late() []string {
	var out []string
	for src, p := range m.parts {
		if u := m.prog.Unsure[src]; u != nil && u.File == nil {
			continue // a new build may not change that
		}
		out = append(out, newer(p.unit.files(), m.built)...)
		if fi, err := os.Stat(p.unit.Product); err == nil {
			out = append(out, newer(p.unit.files(), fi.ModTime())...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// asOf returns the latest result from before then.
func (u *unit) asOf(t time.Time) (compiled, bool) {
	for i, c := range slices.Backward(u.past) {
		if !c.since.After(t) && !saved(c.made, t) {
			return c, i > 0 || u.gap == nil || u.gap.since.After(t) || saved(u.gap.made, t)
		}
	}
	return compiled{}, false
}

func saved(files map[string]version, t time.Time) bool {
	for f, v := range files {
		if !texts.had(f, v, t.UnixNano()) {
			return true
		}
	}
	return false
}

func (u *unit) remember(c compiled) {
	c.since, c.debug = u.since, nil
	if u.past = append(u.past, c); len(u.past) > history {
		u.forget()
	}
}

// forget drops the oldest result that isn't of the build.
func (u *unit) forget() {
	if u.gap == nil {
		u.gap = &compiled{made: u.past[1].made, since: u.past[1].since}
	}
	u.past = append(slices.Clone(u.past[:1]), u.past[2:]...) // others may still have the old list
}

// thin drops the oldest results of all units that take more than most bytes. A
// header can be in every source, so each save of it brings that many.
func (s *Session) thin(most int) {
	type old struct {
		u *unit
		compiled
	}
	var all []old
	for _, u := range s.units {
		for i := 1; i < len(u.past)-1; i++ {
			all = append(all, old{u, u.past[i]})
			most -= u.past[i].file.Weight()
		}
	}
	slices.SortStableFunc(all, func(a, b old) int { return a.began.Compare(b.began) })
	for _, o := range all {
		if most >= 0 {
			return
		}
		most += o.file.Weight()
		o.u.forget()
	}
}

func system(path string) bool {
	if path == "" || strings.HasPrefix(filepath.Base(path), "agent-") && filepath.Base(filepath.Dir(path)) == "hotcraft" {
		return true
	}
	return slices.ContainsFunc([]string{"/lib/", "/lib64/", "/usr/lib/", "/usr/lib32/", "/usr/lib64/", "/usr/libexec/", "/System/"}, func(d string) bool {
		return strings.HasPrefix(path, d)
	})
}

func (s *Session) look() error {
	list, err := s.Conn.Images()
	if err != nil {
		return err
	}
	libs, loaded := s.libs, s.loaded
	s.libs, s.loaded = nil, list
	now := map[uint64]*module{}
	for _, l := range list {
		if l.From == s.Conn.Exe {
			s.exe.at, s.exe.prog.TLSModule = l.Image, l.TLSModule
			continue
		}
		m, ok := s.images[l.ID]
		if !ok && !system(l.Path) {
			if m, err = s.open(l); err != nil {
				s.libs, s.loaded = libs, loaded
				return err
			}
		}
		now[l.ID] = m
		if m != nil {
			s.libs = append(s.libs, m)
		}
	}
	for id, m := range s.images {
		if _, ok := now[id]; !ok && m != nil {
			s.gone(m)
		}
	}
	s.images = now
	if err := s.Conn.Meet(); err != nil {
		return err
	}
	s.warnOfUnwinders()
	s.comers = slices.DeleteFunc(s.comers, func(c comer) bool { _, ok := now[c.at.ID]; return !ok })
	if s.basis == nil {
		mark(s.units, s.modules())
	}
	return nil
}

// gone forgets a library that was closed. Another one can be loaded where it was.
func (s *Session) gone(m *module) {
	s.starting = slices.DeleteFunc(s.starting, func(n starting) bool { return n.in == m })
	inside := func(at uint64) bool { return at >= m.at.From && at < m.at.To }
	loaded := func(o span) bool {
		return slices.ContainsFunc(m.rooms.all, func(r room) bool { return o.to > r.code && o.to <= r.codeEnd })
	}
	s.objects = slices.DeleteFunc(s.objects, func(o object) bool {
		return slices.ContainsFunc(o.funcs, loaded) && s.Conn.Forget(o.id) == nil
	})
	s.calls.code = slices.DeleteFunc(s.calls.code, loaded)
	s.vacate(m)
	s.gates.forget(inside, s.Conn.Forks.None())
	moved := func(o link.Moved) bool { return inside(o.From) }
	s.old.all, s.old.vars = slices.DeleteFunc(s.old.all, moved), slices.DeleteFunc(s.old.vars, moved)
	maps.DeleteFunc(s.replaced, func(at uint64, _ *replaced) bool { return inside(at) })
	maps.DeleteFunc(s.resumes, func(_ uint64, f *function) bool { return f.in == m })
	s.patched = slices.DeleteFunc(s.patched, func(f Function) bool { return f.of.in == m })
	maps.DeleteFunc(s.calls.stubs, func(at [2]uint64, _ stub) bool { return inside(at[0]) })
	maps.DeleteFunc(s.calls.on, func(f *counted, _ bool) bool { return f.in == m })
}

func libraries(db, exe string) (out []string) {
	add := func(dir string, f os.DirEntry) {
		n, path := f.Name(), filepath.Join(dir, f.Name())
		if f.Type().IsRegular() && (strings.HasSuffix(n, ".so") || strings.Contains(n, ".so.") || strings.HasSuffix(n, ".dylib")) && !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	if record.Is(db) {
		out = record.Libraries(db)
	} else {
		if fi, err := os.Stat(db); err == nil && !fi.IsDir() {
			db = filepath.Dir(db)
		}
		filepath.WalkDir(db, func(path string, f os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if n := f.Name(); f.IsDir() && (n == ".git" || n == "node_modules") {
				return filepath.SkipDir
			}
			add(filepath.Dir(path), f)
			return nil
		})
	}
	near, _ := os.ReadDir(filepath.Dir(exe))
	for _, f := range near {
		add(filepath.Dir(exe), f)
	}
	return out
}

func openLibrary(path string) *image.Image {
	im, err := image.Open(path)
	if err != nil {
		return image.Stripped(path)
	}
	return im
}

func inLibrary(entries []compdb.Entry, im *image.Image) []*member {
	if im == nil {
		return nil
	}
	if im.Listed() {
		in, _ := members(entries, im)
		return slices.DeleteFunc(in, func(m *member) bool { return m.unit < 0 && m.unsure == "" && !im.Named() })
	}
	var in []*member
	for _, e := range entries {
		o, err := image.Open(e.Made())
		if err != nil {
			continue
		}
		n, all := 0, true
		for name, y := range o.Globals {
			if y.Func && !y.Weak {
				n, all = n+1, all && im.Library.Names[name]
			}
		}
		if all && n > 0 {
			in = append(in, &member{Entry: e, unit: -1, unsure: fmt.Sprintf("%s has the functions of %s but not its name: build it with -g, and don't strip it", filepath.Base(im.Path), filepath.Base(e.Source))})
		}
	}
	return in
}

func (m *member) take(have map[string]*unit) {
	key := m.Key()
	if have[key] == nil {
		have[key] = &unit{Entry: m.Entry, key: key}
	}
	m.of = have[key]
	m.of.objects = m.objects
}

// foreign reports whether another file has the same name as the library's.
func (m *module) foreign(f *obj.File) bool {
	found := false
	for n, s := range f.Defs {
		if s.Global && !s.Weak && s.Atom != nil && s.Atom.Kind == obj.Text {
			if _, ok := m.im.Globals[n]; ok || m.im.Library.Names[n] {
				return false
			}
			found = true
		}
	}
	return found
}

// open returns nil if no source of the project is in the library, or if some
// aren't compiled yet.
func (s *Session) open(l agent.Loaded) (*module, error) {
	fi, err := os.Stat(l.Path)
	if err != nil {
		return nil, nil
	}
	im := openLibrary(l.Path)
	in := inLibrary(s.entries, im)
	if len(in) == 0 {
		return nil, nil
	}
	m := newModule(l.Path, im)
	m.at, m.built, m.fresh = l.Image, fi.ModTime(), true
	m.proof.built, m.proof.version = m.built, version{fi.Size(), fi.ModTime().UnixNano()}
	st, _ := fi.Sys().(*syscall.Stat_t)
	why := ""
	if s.joined && !s.loadedFrom(l) || st == nil || uint64(st.Ino) != l.Inode || uint64(fi.Size()) != l.Size || uint64(fi.ModTime().UnixNano()) != l.ModifiedAt {
		why = m.name() + " was replaced after the program had loaded it"
	}
	if s.joined {
		if ok, err := s.Conn.Keep(l.From); err != nil || !ok {
			return nil, cmp.Or(err, agent.ErrClosed)
		}
		same, err := image.Same(l.Path, func(at, n uint64) ([]byte, error) { return s.Conn.Read(at+l.Slide, n) })
		if err != nil {
			return nil, err
		}
		if !same && why == "" {
			why = "the code of " + m.name() + " isn't what its file has: a debugger has set breakpoints in it, or it was built again"
		}
		for _, n := range s.memo.Libraries {
			if n.Path == m.path && n.PID != s.memo.PID {
				why = fmt.Sprintf("an hcc that has ended (pid %d) patched %s at %s, and only that one knew what it runs now", n.PID, m.name(), agent.When(n.At))
			}
		}
	}

	have := map[string]*unit{}
	know := func(u *unit) {
		have[u.key] = u
		if u.optimised != nil {
			have[u.optimised.Key()] = u
		}
	}
	for _, c := range s.comers {
		for _, e := range c.in {
			know(e.of)
		}
	}
	for _, u := range s.units {
		know(u)
	}
	p := m.prog
	p.Library, p.Lasting = true, l.ID <= s.Conn.FirstImages
	p.ExecStack = p.ExecStack || s.exe.prog.ExecStack
	p.TLSModule, p.Late = l.TLSModule, !im.Library.StaticTLS && (!p.Lasting || s.joined || l.TLSOffset == 0)
	if runtime.GOOS == "darwin" {
		p.Header = l.From
	}
	if !p.Late {
		p.TLSBase = l.TLSOffset
	}
	var stale []*unit
	for _, e := range in {
		if e.take(have); !e.of.current() && !missing(e.Source) {
			stale = append(stale, e.of)
		}
	}
	if s.basis != nil {
		s.postpone(m, in, stale, why)
		return m, nil
	}
	m.lacks = m.older(in)
	c := comer{module: m, in: in, why: why}
	for _, u := range stale {
		// The library may be made from a save that hotcraft hasn't seen yet. Any
		// other is compiled as usual, when it is noticed.
		if u.mistake == nil && (u.made == nil || len(newer(u.files(), m.builtFrom(u))) == 0) {
			c.units = append(c.units, u)
		} else if u.mistake != nil && !slices.Contains(s.busy, u) {
			s.mistaken = errors.Join(s.mistaken, u.mistake)
		}
	}
	if len(c.units) > 0 {
		s.comers = append(s.comers, c)
		return nil, nil
	}
	if !s.fit(m, in, func(*unit) string { return why }) {
		return nil, nil
	}
	return m, nil
}

// A comer is a library that has to wait for a compile. Until then hotcraft
// leaves it alone.
type comer struct {
	*module
	in    []*member
	units []*unit
	why   string
}

func (m *module) older(in []*member) bool {
	return slices.ContainsFunc(in, func(e *member) bool { return m.precedes(e.of) })
}

// precedes reports whether a unit or its command changed after the library was
// built.
func (m *module) precedes(u *unit) bool {
	t := m.builtFrom(u)
	return u.since.After(t) || len(newer(u.files(), t)) > 0
}

// meet compiles what is missing of the libraries that were loaded.
func (s *Session) meet() error {
	if len(s.comers) == 0 {
		return nil
	}
	for len(s.comers) > 0 {
		c := s.comers[0]
		for _, u := range c.units {
			u.keep = s.object(u)
		}
		_, errs := s.compileWhile(c.units, s.meanwhile)
		if err := context.Cause(s.ctx); err != nil {
			return err
		}
		for i, err := range errs {
			if err != nil {
				c.units[i].pending = true
				s.mistaken = errors.Join(s.mistaken, err)
			}
		}
		if len(s.comers) == 0 || s.comers[0].module != c.module {
			continue // the program has closed it
		}
		s.comers = s.comers[1:]
		if s.fit(c.module, c.in, func(*unit) string { return c.why }) {
			s.images[c.at.ID] = c.module
			delete(s.strange, c.at.ID)
		}
	}
	return s.look()
}

// borrow adds the units that only a library has.
func (s *Session) borrow(in []*member) {
	for _, e := range in {
		if !slices.Contains(s.units, e.of) {
			e.of.lib = true
			s.units = append(s.units, e.of)
			s.others = slices.DeleteFunc(s.others, func(f string) bool { return f == e.Source })
			if s.quick().all {
				e.of.edited = true
				s.speedUp(e.of)
			}
		}
	}
}

// fit finds out what a library has of its files, which are compiled. It returns
// false if it has nothing of them. why says why a file can't be patched there.
func (s *Session) fit(m *module, in []*member, why func(*unit) string) bool {
	in = slices.DeleteFunc(in, func(e *member) bool {
		c, ok := e.of.asOf(m.builtFrom(e.of))
		if c.file == nil || !ok {
			c = e.of.last
		}
		return c.file != nil && m.foreign(c.file)
	})
	if len(in) == 0 {
		return false
	}
	for _, e := range in {
		delete(s.exe.prog.Spare, e.Source) // the program has it from the library
	}
	s.borrow(in)
	p := m.prog
	p.Globals = m.known(m.im.Globals)
	for n, k := range p.Globals {
		if k.Open = m.im.Library.Names[n]; m.im.Library.Exports[n] {
			k.Bind = n
		}
	}
	s.fill(m, in, func(u *unit) (compiled, string) {
		t := m.builtFrom(u)
		c, ok := u.asOf(t)
		switch why := why(u); {
		case why != "":
			return compiled{}, why
		case u.optimised != nil:
			return compiled{}, fmt.Sprintf("%s ran without optimisation already when %s was loaded", filepath.Base(u.Source), m.name())
		case u.last.file == nil && missing(u.Source):
			return compiled{}, fmt.Sprintf("%s is gone, and %s still has its old code", filepath.Base(u.Source), m.name())
		case u.last.file == nil:
			return compiled{}, filepath.Base(u.Source) + " doesn't compile"
		case !ok || u.made == nil && len(newer(u.files(), t)) == 0:
			return compiled{}, fmt.Sprintf("%s was changed after %s was built", filepath.Base(u.Source), m.name())
		}
		if i := slices.IndexFunc(in, func(e *member) bool { return e.of == u }); !c.fast {
			if why := s.misfits(m, in[i], c); why != "" {
				return compiled{}, why
			}
		}
		return c, ""
	})
	m.slide(m.at.Slide)
	p.Page = s.Conn.Page
	s.lookups(m)
	s.locate(m)
	return true
}

// lookups lets the linker ask the program about a library's symbols.
func (s *Session) lookups(m *module) {
	p := m.prog
	p.Lookup = func(name string) (uint64, error) {
		if at := s.descriptor(name); at != 0 {
			return m.need(at, nil)
		}
		if v, err := s.slot(m, name); v != 0 || err != nil {
			return m.need(v, err)
		}
		if v, err := s.Conn.Dlsym(name); v != 0 || err != nil {
			return m.need(v, err)
		}
		return m.need(s.Conn.DlsymIn(m.at.From, name))
	}
	p.Near = func(o *link.Program) link.Bond {
		for _, l := range s.libs {
			if l == m || l.prog == o {
				if _, err := s.global(l); err != nil || l.prog.Odd {
					return link.Doubtful
				}
			}
		}
		return s.loads().near(m.at.ID, o.Loaded)
	}
	p.Under = func(o *link.Program) bool { return s.loads().under(m.at.ID, o.Loaded) }
	p.Use = func(o *link.Program) { m.use(s, o) }
	p.Binds = sync.OnceValue(m.binds)
	p.Another = func(name string, gone bool) (string, error) { return s.another(m, name, gone) }
	p.Bound = func(name string, own uint64) (uint64, error) { return m.need(s.boundTo(m, name, own)) }
	p.Thread = func(name string) (uint64, uint64, error) { return s.thread(m, name) }
	s.house(m)
}

// loadedFrom reports whether a library's file is still the one it was loaded
// from. On macOS, each build has a number of its own in the header.
func (s *Session) loadedFrom(l agent.Loaded) bool {
	if runtime.GOOS != "linux" {
		return true
	}
	maps, _ := os.ReadFile(pause.Proc(int(s.Conn.PID), "maps"))
	_, line, _ := strings.Cut("\n"+string(maps), fmt.Sprintf("\n%08x-", l.From))
	line, _, _ = strings.Cut(line, "\n")
	return strings.HasSuffix(line, " "+l.Path)
}

// another returns who else has a name that is new in a module, or gone from it,
// if the loader could take the other one. macOS remembers the library of each.
func (s *Session) another(m *module, name string, gone bool) (string, error) {
	if runtime.GOOS == "darwin" && !gone {
		return "", nil
	}
	for _, o := range s.modules() {
		if yes, err := s.rival(m, o, name, s.global); yes || err != nil {
			return o.name(), err
		}
	}
	if m == s.exe && !gone {
		return "", nil // it comes first
	}
	at, err := s.Conn.Dlsym(name)
	for _, l := range s.loaded {
		if at >= l.From && at < l.To && l.From != m.at.From && (gone || !m.prog.Lasting || l.ID < m.at.ID) {
			if l.From == s.exe.at.From {
				return s.exe.name(), err
			}
			return filepath.Base(l.Path), err
		}
	}
	return "", err
}

// rival reports whether the loader could take what one module has under a name
// for the other one (Linux).
func (s *Session) rival(m, o *module, name string, global func(*module) (bool, error)) (bool, error) {
	k := o.prog.Globals[name]
	_, built := o.im.Globals[name]
	added := k != nil && k.Added || !built && o.prog.Has(name)
	if o == m || k == nil && !added || runtime.GOOS == "darwin" {
		return false, nil
	}
	seen, all := added || o.im.Library.Names[name], s.exe.im.Library.Names["main"] // it was linked with -rdynamic
	switch {
	case m.prog.Lasting && o.prog.Lasting:
		return seen || o == s.exe, nil // the linker exports it if a library has it too
	case m == s.exe:
		return seen && all, nil
	case o == s.exe:
		return o.im.Library.Names[name] || added && all, nil
	case !seen || m.prog.Lasting || o.prog.Lasting:
		return seen, nil
	}
	for _, l := range []*module{m, o} {
		if yes, err := global(l); yes || err != nil {
			return yes, err
		}
	}
	return s.loads().together(m.at.ID, o.at.ID), nil
}

// global reports whether the loader finds the names of a library that was
// loaded later for all others: with RTLD_GLOBAL, which a program can also ask
// for later. If others have all these names too, it may.
func (s *Session) global(m *module) (bool, error) {
	if p := m.prog; p.Scope == link.Opened {
		scope, _, err := s.scope(m)
		if err != nil {
			return false, err
		}
		if scope != link.Opened {
			p.Scope, p.Odd = scope, true // what came before that didn't find them
		}
	}
	return m.prog.Scope == link.Global, nil
}

// rivals says which changes since the build would have the loader take another
// module's function or variable, if it loaded the libraries that are new with them.
func (s *Session) rivals() ([]string, error) {
	return s.clashes(func(m, o *module) bool { return m.fresh || o.fresh }, s.global)
}

// unlink forgets the changes that were linked. Those that are live are in
// Objects then.
func (s *Session) unlink() {
	for _, m := range s.modules() {
		m.prog.Next = nil
	}
}

func (s *Session) clashes(of func(m, o *module) bool, global func(*module) (bool, error)) ([]string, error) {
	mods := s.modules()
	if runtime.GOOS == "darwin" {
		return nil, nil
	}
	var reasons []string
	find := func(m *module, src, format string, names map[string]*obj.Sym, skip func(name string) bool) error {
		for _, n := range slices.Sorted(maps.Keys(names)) {
			if skip(n) {
				continue
			}
			for _, o := range mods {
				if o == m || o.parts[src] != nil || !of(m, o) {
					continue
				}
				if yes, err := s.rival(m, o, n, global); err != nil {
					return err
				} else if yes {
					reasons = append(reasons, fmt.Sprintf(format, n, filepath.Base(src), o.name()))
				}
			}
		}
		return nil
	}
	for _, m := range mods {
		latest := m.prog.Latest()
		for _, src := range slices.Sorted(maps.Keys(latest)) {
			was, is := &obj.File{}, latest[src]
			if p := m.parts[src]; p != nil && p.built != nil {
				was = p.built
			}
			if was == is {
				continue
			}
			if err := errors.Join(find(m, src, "%s is in %s now, and %s has one too, which the loader may take", is.Defs, func(n string) bool {
				_, ok := m.im.Globals[n]
				return ok || !link.Shown(is, n)
			}), find(m, src, "%s isn't in %s any more, and %s has one too, which the program would use then", was.Defs, func(n string) bool {
				return !link.Shown(was, n) || m.prog.Has(n)
			})); err != nil {
				return nil, err
			}
		}
	}
	return demangle(reasons), nil
}

// later returns the reasons for a build that only libraries give that a new
// process loads after its start. It doesn't ask the program, which may hang or
// have ended.
func (s *Session) later() ([]string, error) {
	defer s.unlink()
	for _, m := range s.modules() {
		m.prog.Next = maps.Clone(m.prog.Objects)
		for src, p := range m.parts {
			if m.prog.Next[src] != nil && p.unit != nil && p.unit.last.file != nil {
				m.prog.Next[src] = p.unit.last.file
			}
		}
	}
	return s.clashes(func(m, o *module) bool { return !m.prog.Lasting || !o.prog.Lasting }, func(m *module) (bool, error) { return m.prog.Scope == link.Global, nil })
}

// builtFrom returns how new a source can be in the module. A copy of a library
// is newer than what it was linked from.
func (m *module) builtFrom(u *unit) time.Time {
	if fi, err := os.Stat(u.Made()); err == nil && fi.ModTime().Before(m.built) {
		return fi.ModTime()
	}
	return m.built
}

// descriptor is for macOS, where dlsym returns a thread's own variable instead.
func (s *Session) descriptor(name string) uint64 {
	if runtime.GOOS != "darwin" {
		return 0
	}
	for _, m := range s.modules() {
		if y := m.im.Globals[name]; y.TLS {
			return y.Addr + m.at.Slide
		}
	}
	return 0
}

// slot returns what the loader has bound a symbol to, or 0.
func (s *Session) slot(m *module, name string) (uint64, error) {
	at, ok := m.im.Library.Slots[name]
	if !ok {
		return 0, nil
	}
	b, err := s.Conn.Read(at+m.at.Slide, 8)
	if err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint64(b)
	if own, ok := m.im.Globals[name]; v >= m.at.From && v < m.at.To && (!ok || v != own.Addr+m.at.Slide) {
		return 0, nil // not bound before the first call
	}
	return v, nil
}

// boundTo returns where a library's references to its own symbol go: the loader
// may have taken another module's.
func (s *Session) boundTo(m *module, name string, own uint64) (uint64, error) {
	if v, err := s.slot(m, name); v != 0 || err != nil {
		return v, err
	}
	if _, ok := m.im.Library.Slots[name]; !ok && runtime.GOOS == "linux" && m.refersTo(name) {
		return own, nil // the linker has bound it
	}
	v, err := s.Conn.Dlsym(name)
	if v != 0 || err != nil {
		return v, err
	}
	if runtime.GOOS == "darwin" && !m.im.Globals[name].Func && slices.ContainsFunc(s.modules(), func(o *module) bool { return o != m && o.im.Library.Exports[name] }) {
		return 0, fmt.Errorf("several libraries have %s, and hcc can't tell which one %s uses", name, m.name())
	}
	return own, nil
}

// values says which libraries that were loaded later would have old initial
// values again. The program loads them before hcc can change that.
func (s *Session) values() (out []string) {
	for _, path := range slices.Sorted(maps.Keys(s.dated)) {
		m := s.dated[path]
		if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(m.built) {
			delete(s.dated, path)
			continue
		}
		for _, src := range slices.Sorted(maps.Keys(m.prog.Objects)) {
			if p := m.parts[src]; p != nil && p.built != nil {
				out = append(out, m.dates(link.Initials(p.built, m.prog.Objects[src]))...)
			}
		}
	}
	return out
}

func (m *module) dates(names []string) (out []string) {
	for _, n := range demangle(slices.Clone(names)) {
		out = append(out, fmt.Sprintf("%s has the old initial value of %s", m.name(), n))
	}
	return out
}

// binds reports whether the linker bound a library's calls of its own functions
// (-Bsymbolic-functions).
func (m *module) binds() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for n := range m.im.Library.Exports {
		if _, ok := m.im.Library.Slots[n]; !ok && m.im.Globals[n].Func && m.refersTo(n) {
			return true
		}
	}
	return false
}

func (m *module) refersTo(name string) bool {
	if m.uses == nil {
		m.uses = map[string]bool{}
		for _, f := range m.prog.Objects {
			for _, a := range f.Atoms {
				if a.Kind != obj.Text {
					continue
				}
				for _, r := range a.Relocs {
					if r.Sym != nil && r.Sym.Global {
						m.uses[r.Sym.Name] = true
					}
				}
			}
		}
	}
	return m.uses[name]
}

func (s *Session) thread(m *module, name string) (uint64, uint64, error) {
	if at, ok := m.im.Library.Threads[name]; ok {
		b, err := s.Conn.Read(at+m.at.Slide, 16)
		if err != nil {
			return 0, 0, err
		}
		module := binary.LittleEndian.Uint64(b)
		m.needs = append(m.needs, s.Conn.WithThreads(module))
		return module, binary.LittleEndian.Uint64(b[8:]), nil
	}
	var found []*module
	for _, o := range s.modules() {
		if o.im.Globals[name].TLS && o.im.Library.Names[name] {
			found = append(found, o)
		}
	}
	if at, ok := m.im.Library.Found[name]; ok && len(found) > 1 {
		b, err := s.Conn.Read(at+m.at.Slide, 16)
		if err != nil {
			return 0, 0, err
		}
		found = slices.DeleteFunc(found, func(o *module) bool { return !s.leadsTo(binary.LittleEndian.Uint64(b[8:]), o, name) })
	}
	switch len(found) {
	case 0:
		return 0, 0, fmt.Errorf("the program has no thread-local variable %s, nor do its libraries", name)
	case 1:
		m.need(found[0].at.From, nil)
		return found[0].at.TLSModule, found[0].im.Globals[name].Addr, nil
	}
	return 0, 0, fmt.Errorf("several libraries have the thread-local variable %s", name)
}

// leadsTo reports whether the loader has written v into a descriptor for the module's
// thread-local: its offset from the thread pointer, or where its module and its offset there are.
func (s *Session) leadsTo(v uint64, m *module, name string) bool {
	own := m.im.Globals[name].Addr
	if m.at.TLSOffset != 0 && v == m.at.TLSOffset+own {
		return true
	}
	b, err := s.Conn.Read(v, 16)
	return err == nil && binary.LittleEndian.Uint64(b) == m.at.TLSModule && binary.LittleEndian.Uint64(b[8:]) == own
}

// Behind means that a library runs without the latest changes until something is
// compiled. The program waits for that, but not for long.
type Behind struct{ Libraries []string }

func (e *Behind) Error() string {
	return strings.Join(e.Libraries, ", ") + ": the latest changes have to be compiled first"
}

// lacking lists the libraries that lack changes, of those that were just loaded.
func (s *Session) lacking() (out []string) {
	for _, c := range s.comers {
		if c.lacks {
			out = append(out, c.name())
		}
	}
	for _, m := range s.libs {
		if m.fresh && m.lacks {
			out = append(out, m.name())
		}
	}
	if s.basis == nil {
		return out
	}
	have := map[string]*unit{}
	for _, u := range s.units {
		have[u.key] = u
	}
	list, _ := s.Conn.Images()
	for _, l := range list {
		fi, err := os.Stat(l.Path)
		if _, ok := s.images[l.ID]; ok || err != nil || system(l.Path) || l.From == s.Conn.Exe {
			continue
		}
		m := &module{path: l.Path, built: fi.ModTime()}
		in := inLibrary(s.entries, openLibrary(l.Path))
		for _, e := range in {
			e.of = cmp.Or(have[e.Key()], &unit{Entry: e.Entry})
		}
		if m.older(in) {
			out = append(out, m.name())
		}
	}
	return out
}

// announce says so if a library has to wait.
func (s *Session) announce() {
	if names := s.lacking(); len(names) > 0 {
		s.arrived(&Result{}, &Behind{names}, 0)
	}
}

func (s *Session) arrived(res *Result, err error, took time.Duration) {
	if s.Brought != nil {
		s.Brought(res, err, took)
	}
}

// serve gives the libraries that were just loaded what is compiled already. If
// nothing is missing then, the program goes on. It returns false if there is
// more to do.
func (s *Session) serve(n uint32) bool {
	t0, done := time.Now(), false
	if s.basis == nil {
		res := &Result{}
		ctx, asked := s.ctx, s.asked
		s.ctx, s.asked, s.serving = s.despite(), 2, true
		err := s.update(nil, nil, res)
		s.ctx, s.asked, s.serving = ctx, asked, false
		s.release()
		if err != nil {
			return false
		}
		if done = len(s.comers) == 0; len(res.Patched)+len(res.Without)+len(res.Kept) > 0 || s.mistaken != nil {
			s.arrived(res, s.mistaken, time.Since(t0))
			s.mistaken = nil
		}
	}
	if len(s.lacking()) == 0 {
		s.Conn.Go(n)
	}
	return done
}

// meanwhile serves the program until done is closed.
func (s *Session) meanwhile(done <-chan struct{}) {
	for loads := s.Loads(); ; {
		select {
		case <-done:
			return
		case n := <-loads:
			if !s.serve(n) {
				s.announce()
				s.Conn.Later(n)
				loads = nil
			}
		}
	}
}

// Loaded patches libraries that were just loaded, as their files are older than
// the edits, and lets the program go on. n is what Loads got.
func (s *Session) Loaded(ctx context.Context, n uint32, coming bool) (*Result, error) {
	defer s.Until(ctx)()
	s.asked = 2
	res := &Result{}
	if s.serve(n) {
		return res, nil
	}
	if s.basis != nil || len(s.comers) > 0 {
		s.announce()
	}
	err := s.Learn()
	if err == nil {
		err = s.update(nil, nil, res)
	}
	if s.cut(err) {
		return res, err // the program still waits
	}
	if res.Ahead = errors.As(err, new(*link.Restart)) && s.ahead(); res.Ahead && coming {
		if waits, _ := s.Conn.Claim(); waits {
			s.release()
			return res, ErrAhead
		}
	}
	defer s.Conn.Go(n)
	if errors.Is(err, ErrWaiting) {
		return res, err
	}
	s.release()
	if !errors.As(err, new(*Debugger)) { // or the next save tries again
		s.settled()
	}
	err, s.mistaken = errors.Join(err, s.mistaken), nil
	return res, err
}

func (s *Session) settled() {
	for _, m := range s.libs {
		m.fresh = false
	}
}

func (s *Session) Loads() <-chan uint32 {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.Loads()
}

// Pass lets the program go on without a compile.
func (s *Session) Pass(n uint32) {
	if !s.serve(n) {
		s.announce()
	}
	s.Conn.Go(n)
}

func (s *Session) Blocked() []string {
	var out []string
	if s.exe.im.Bare {
		out = append(out, s.exe.name()+" doesn't say what it was built from, so only edits of its libraries go live")
	}
	for _, m := range s.libs {
		for _, u := range m.prog.Unsure {
			if why := u.Why + ". Its edits are refused"; !slices.Contains(out, why) {
				out = append(out, why)
			}
		}
	}
	slices.Sort(out)
	return out
}

// hold starts with the first edit that a library's file can't have.
func (s *Session) hold() error {
	if s.held || !slices.ContainsFunc(s.units, func(u *unit) bool { return len(u.past) > 1 || u.lib && s.dropped(u.Source) }) {
		return nil
	}
	s.held = true
	return s.Conn.HoldLoads()
}

func (s *Session) away(units []*unit, before []compiled, saved map[string]bool, all bool) (out, values []string) {
	for i, u := range units {
		if u.lib && !u.news && !s.part(u) && (all || saved[u.Source]) && unlike(before[i].file, u.last.file) && !slices.Contains(out, u.Source) {
			out = append(out, u.Source)
			if a, b := before[i].file, u.last.file; a != nil && b != nil {
				values = append(values, link.Initials(a, b)...)
			}
		}
	}
	return out, demangle(values)
}

func unlike(a, b *obj.File) bool {
	if a == nil || b == nil {
		return a != b
	}
	pairs, why := obj.Same(a, b)
	return why != "" || len(pairs) > 0
}

// update brings all modules up to date, or none.
func (s *Session) update(units []*unit, saved map[string]bool, res *Result) error {
	start := *res
	return forbidden(s.steady(func() error {
		*res = start
		err := s.started()
		if err == nil {
			err = s.arm()
		}
		if err == nil {
			err = s.patch(units, saved, res)
		}
		return err
	}))
}

// forbidden asks for a restart if the program can't be patched as it runs.
func forbidden(err error) error {
	for _, why := range []error{agent.ErrForbidden, agent.ErrRestricted, agent.ErrTaken} {
		if errors.Is(err, why) {
			return &link.Restart{Reasons: []string{why.Error()}}
		}
	}
	return err
}

// steady does something again if the program closed a library meanwhile.
func (s *Session) steady(do func() error) error {
	limit := 3 * time.Second
	if s.serving {
		limit = 500 * time.Millisecond // a thread of the program waits
	}
	t0, pause := time.Now(), time.Millisecond
	for {
		err := s.look()
		if err == nil && !s.serving {
			err = s.meet()
		}
		if err == nil {
			s.settle()
			err = do()
		}
		if !errors.Is(err, agent.ErrClosed) || errors.As(err, new(*HookEnded)) || time.Since(t0) > limit {
			return err
		}
		select {
		case <-time.After(pause):
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		}
		pause = min(4*pause, limit/8)
	}
}

// due returns the result that a part gets with a save of units. The program
// and its libraries have to agree, so one that was just loaded gets no change
// that didn't get into the program.
func (s *Session) due(p *part, units []*unit) compiled {
	u := p.unit
	switch {
	case s.still || slices.Contains(units, u):
		return u.last
	case !u.refused() && p.in.prog.Objects[u.Source].Compiled() == u.last.file:
		return u.last // the save that the library was made from comes next
	}
	return u.live()
}

// ErrAhead means that a library was built from a save that was kept out of the
// program so far. The program still waits.
var ErrAhead = errors.New("a library was built from a save that isn't in the program yet")

func (s *Session) ahead() bool {
	return slices.ContainsFunc(s.libs, func(m *module) bool {
		return m.fresh && slices.ContainsFunc(slices.Collect(maps.Values(m.parts)), func(p *part) bool {
			return p.unit.refused() && m.prog.Objects[p.unit.Source].Compiled() == p.unit.last.file
		})
	})
}

func (u *unit) refused() bool { return u.was.file != nil && (u.pending || u.with != nil) }

func (s *Session) behind(m *module, units []*unit) []*part {
	var out []*part
	for src, p := range m.parts {
		u := m.prog.Unsure[src]
		if slices.Contains(units, p.unit) || m.fresh && (u == nil || u.File != nil) && m.prog.Objects[src].Compiled() != s.due(p, units).file {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *part) int { return cmp.Compare(a.unit.Source, b.unit.Source) })
	return out
}

// plan finds out what changes in each module, or why that can't be patched. It
// doesn't need the program, which a debugger may have stopped.
func (s *Session) plan(units []*unit, res *Result) (*search, error) {
	q := &search{Session: s, saved: units, mods: s.modules(), asked: map[string]bool{}}
	for _, m := range q.mods {
		is := link.Part{Program: m.prog}
		list := s.behind(m, units)
		for _, p := range list {
			is.Changes = append(is.Changes, link.Change{Source: p.unit.Source, New: s.due(p, units).file})
		}
		q.parts, q.behind = append(q.parts, is), append(q.behind, list)
	}
	if units != nil {
		for _, u := range s.units {
			old := s.exe.prog.Spare[u.Source]
			if !u.lib && !s.part(u) && (slices.Contains(units, u) || old != nil && old.Compiled() != u.last.file) {
				q.add(u, link.Change{})
			}
		}
		q.gone()
	}
	matched := q.match(false)
	all := slices.Concat(q.behind...)
	var first []string
	if units != nil {
		q.carried, first = s.carry(all)
		if len(q.carried.types) > 0 {
			matched = q.match(true) // a new layout changes the code of lambdas too
			q.carried, first = s.carry(all)
		}
		if res.carried = len(q.carried.names) > 0; res.carried && res.broken != nil {
			return nil, res.broken
		}
	}
	reasons := slices.Concat(res.reasons, matched, q.orphans.Reasons)
	for _, p := range all {
		if p.in.prog.Unsure[p.unit.Source] == nil {
			changed := append(layout.Changed(p.types, p.next.types), q.back(p)...)
			if longer := p.longer(); len(longer) > 0 && len(q.carried.names) == 0 {
				changed = slices.DeleteFunc(changed, func(n string) bool { // the linker refuses those that can't move
					v, ok := strings.CutPrefix(n, "variable ")
					v = v[strings.LastIndex(v, ":")+1:]
					return ok && !strings.Contains(p.types[n]+p.next.types[n], "\n") && slices.ContainsFunc(longer, func(s string) bool { return strings.Contains(s, v) })
				})
			}
			reasons = append(reasons, changedTypes(s.withoutTemplates(p, changed), p.types, p.next.types, q.carried.types)...)
		}
	}
	if len(reasons)+len(first) == 0 {
		return q, nil
	}
	// A changed type also changes the variables and lambdas that hold it.
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)
	isLayout := func(r string) bool { return strings.HasPrefix(r, "the layout of ") && !strings.Contains(r, "lambda") }
	if slices.ContainsFunc(reasons, isLayout) {
		reasons = slices.DeleteFunc(reasons, func(r string) bool { return !isLayout(r) })
	}
	return nil, &link.Restart{Reasons: distinct(demangle(append(first, reasons...))), Missing: q.orphans.Missing}
}

// patch leaves the program alone if it returns an error. Without units, it is
// about libraries that were just loaded.
func (s *Session) patch(units []*unit, saved map[string]bool, res *Result) error {
	t0 := time.Now()
	q, err := s.plan(units, res)
	if err != nil {
		return err
	}
	q.adapt()
	files := map[string]bool{}
	maps.Copy(files, saved)
	for i, m := range q.mods {
		if m.fresh && slices.ContainsFunc(slices.Collect(maps.Values(m.parts)), func(p *part) bool {
			return p.unit.refused() && !slices.Contains(units, p.unit) && unlike(p.unit.was.file, p.unit.last.file)
		}) {
			res.Without = append(res.Without, m.name())
		}
		for j, p := range q.behind[i] {
			if m.fresh {
				for _, f := range newer(p.unit.files(), m.built) {
					files[f] = true
				}
			}
			if err := s.setApart(m, p, &q.parts[i].Changes[j], slices.Contains(units, p.unit)); err != nil {
				return err
			}
		}
	}
	for _, m := range q.mods {
		m.needs, m.prog.Holds = nil, nil
		// Code that ran while it was loaded may have begun threads.
		ran := slices.ContainsFunc(slices.Collect(maps.Values(m.prog.Objects)), func(f *obj.File) bool {
			return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool { return a.Kind == obj.Init })
		})
		if m.fresh && units == nil && !s.joined && !ran {
			m.prog.Holds = func(k *link.Known, value []byte) bool {
				now, err := s.Conn.Read(k.Addr, uint64(len(value)))
				return err == nil && bytes.Equal(now, value)
			}
		}
	}
	defer s.unlink()
	patches, err := q.link(units != nil)
	if err == nil {
		r := q.strange(patches)
		same, no := s.rivals()
		if r = append(r, same...); no == nil && len(r) == 0 {
			r, no = q.estranged(patches)
		}
		if no != nil {
			err = no
		} else if r = append(r, q.stranded(units, saved, patches)...); s.ctx.Err() != nil {
			err = context.Cause(s.ctx)
		} else if len(r) > 0 {
			err = &link.Restart{Reasons: r}
		} else {
			err = q.apart(units, patches[0].Joined)
		}
	}
	if err != nil {
		return readable(err)
	}
	lone, why, names := q.lost(units, patches)
	if len(why) > 0 {
		return &link.Restart{Reasons: demangle(why), Missing: names}
	}
	res.Link = time.Since(t0) - q.took
	res.Compile += q.took
	res.Sources += len(q.more)
	files = q.brings(files, units, patches[0].Joined)
	other, note := q.left(files, patches)
	if slices.ContainsFunc(patches, func(p *link.Patch) bool { return len(p.Redirects) > 0 }) {
		other = cmp.Or(s.elsewhere(files), other)
	}
	if other != "" {
		return &link.Restart{Reasons: []string{other}}
	}
	by, run := q.by(patches), units != nil || s.joined
	if !run {
		waits, err := s.Conn.Claim()
		if err != nil {
			return err
		}
		run, res.Late = !waits, !waits
	}
	if run { // the libraries are in use
		for _, p := range patches {
			if len(p.Unused) > 0 {
				return readable(&link.Restart{Reasons: p.Unused})
			}
		}
	}
	from := s.origins(units)
	for _, src := range patches[0].Joined {
		from = append(from, origin{src, true, false, q.unit(src).last.made})
	}
	fits, old := s.comparing(from)
	s.fits = fits
	if err := s.change(q.mods, patches, by, res, q.carried, run, func() { q.live(patches, by, res) }); err != nil {
		return err
	}
	for i, m := range q.mods {
		was := m.lone
		m.lone = lone[i]
		res.Left = append(res.Left, s.leftovers(m, was)...)
	}
	s.Conn.Forks.Check(old)
	if note != "" {
		res.Notes = append(res.Notes, note)
	}
	return s.follow(q.mods, patches, res, true)
}

// stranded says which functions are in a library's new file now. hotcraft can't add one to
// a library, so what calls them would stay with the old code.
func (q *search) stranded(units []*unit, saved map[string]bool, patches []*link.Patch) (why []string) {
	var news, late []*unit
	for _, u := range q.units {
		if !q.part(u) && !missing(u.Source) {
			if news = append(news, u); !u.current() {
				late = append(late, u)
			}
		}
	}
	left := slices.ContainsFunc(q.libs, func(m *module) bool {
		return slices.ContainsFunc(slices.Collect(maps.Keys(m.parts)), q.dropped)
	})
	if !left && (len(news) == 0 || !slices.ContainsFunc(patches, func(p *link.Patch) bool { return len(p.Lost) > 0 })) {
		return nil
	}
	q.compile(late)
	var strays []string
	if left {
		strays = q.strays(units, saved)
	}
	t := &hunt{until: time.Now().Add(time.Second), saved: func(f string) bool { return saved[f] }}
	var gone []*unit
	for _, m := range q.libs {
		for _, src := range slices.Sorted(maps.Keys(m.parts)) {
			if q.dropped(src) && (units != nil || m.fresh) {
				gone = append(gone, m.parts[src].unit)
			}
		}
	}
	found := q.standIns(gone, strays, t)
	q.hint(t)
	for _, m := range q.libs {
		for _, src := range slices.Sorted(maps.Keys(m.parts)) {
			if !q.dropped(src) {
				continue
			}
			for _, u := range news {
				if (slices.Contains(units, u) || units == nil && m.fresh) && u.last.file != nil {
					why = append(why, m.renamed(src, u)...)
				}
			}
			if units == nil && !m.fresh {
				continue
			}
			for _, u := range found[m.parts[src].unit] {
				if was := m.prog.Objects[src]; was != nil && len(inBoth(was, src, u.last.file, u.Source)) > 0 {
					q.others = slices.DeleteFunc(q.others, func(f string) bool { return f == u.Source })
				}
				if r := m.renamed(src, u); len(r) > 0 {
					q.around.strayed = true
					why = append(append(why, fmt.Sprintf("%s is gone, and %s still has its old code", filepath.Base(src), m.name())), r...)
				}
			}
		}
	}
	for i, p := range patches {
		for _, n := range p.Lost {
			for _, u := range news {
				before := q.mods[i].prog.Homeless(n) && !slices.Contains(units, u)
				if f := u.last.file; (i > 0 || u.lib) && f != nil && slices.Contains(ownNames(f, u.Source), n) && f.Defs[n].Global && !before {
					why = append(why, fmt.Sprintf("%s is in %s now, and only a build can add a file to a library", n, filepath.Base(u.Source)))
				}
			}
		}
	}
	return distinct(why)
}

// strays returns the sources of this save, or of all since the build if that comes next, for
// which hcc has no command, or can't tell which one.
func (q *search) strays(units []*unit, saved map[string]bool) []string {
	n := &q.around
	now := q.survey()
	return slices.DeleteFunc(slices.Sorted(maps.Keys(n.changed)), func(f string) bool {
		return missing(f) || units != nil && !q.Rebuilds && !saved[f] && !slices.Contains(now, f) && !slices.Contains(n.added, f) ||
			slices.ContainsFunc(q.units, func(u *unit) bool { return u.Source == f })
	})
}

// hunt is one search for the sources that are gone.
type hunt struct {
	until time.Time
	saved func(f string) bool // reports whether the save has a file
	gone  []string            // sources that a file that isn't compiled may have the code of
	left  []string            // those files
}

// standIns compiles the files that may be one of the sources that are gone, each like that
// source: first those that have its names. The others follow if that found nothing, as a
// macro or an included file may make the names, but after a first try only when they are
// saved. The search stops after a while. So the sources take turns, and what was tried
// before comes last.
func (s *Session) standIns(gone []*unit, files []string, t *hunt) map[*unit][]*unit {
	n := &s.around
	may := map[*unit][]*unit{}
	found := func(u *unit) bool {
		return slices.ContainsFunc(may[u], func(v *unit) bool {
			return v.current() && v.last.file != nil && (u.last.file == nil || len(inBoth(u.last.file, u.Source, v.last.file, v.Source)) > 0)
		})
	}
	named := map[*unit][2][]string{}
	for _, u := range gone {
		with, others := likely(u, files)
		named[u] = [2][]string{with, others}
	}
	tried, saved := map[string]bool{}, map[string]bool{} // saved: again, during its compile
	for i := range 2 {
		var late []*unit
		turn := map[*unit]int{}
		for _, u := range gone {
			if i > 0 && found(u) {
				continue
			}
			for k, f := range named[u][i] {
				v := s.standIn(u, f)
				if n.standIns[v.key] == nil {
					n.standIns[v.key] = v
				}
				v = n.standIns[v.key]
				may[u] = append(may[u], v)
				if !v.current() && (i == 0 || n.sought[v.key].IsZero() || t.saved(f)) && !slices.Contains(late, v) {
					late, turn[v] = append(late, v), k
				}
			}
		}
		slices.SortStableFunc(late, func(a, b *unit) int {
			return cmp.Or(n.sought[a.key].Compare(n.sought[b.key]), cmp.Compare(turn[a], turn[b]))
		})
		for some := range slices.Chunk(late, max(s.settings.jobs(), 1)) {
			if !time.Now().Before(t.until) {
				break
			}
			_, errs := s.compile(some)
			for i, v := range some {
				tried[v.key], n.sought[v.key], saved[v.key] = true, time.Now(), errs[i] == nil && !v.current()
			}
		}
	}
	out := map[*unit][]*unit{}
	for _, u := range gone {
		news := false
		var left []string
		for _, v := range may[u] {
			if saved[v.key] {
				continue
			}
			if !v.current() {
				if left = append(left, v.Source); !found(u) {
					id := u.Source + "\n" + v.Source
					news, n.hinted[id] = news || !n.hinted[id] || t.saved(v.Source) && !tried[v.key], true
				}
			} else if v.last.file != nil {
				out[u] = append(out[u], v)
			}
		}
		if news {
			t.gone, t.left = append(t.gone, u.Source), append(t.left, left...)
		}
	}
	return out
}

// hint says which new files may have the code of sources that are gone.
func (s *Session) hint(t *hunt) {
	if len(t.gone) == 0 || s.ctx.Err() != nil || s.Notice == nil {
		return
	}
	list := func(files []string) string {
		var names []string
		for _, f := range distinct(files) {
			names = append(names, filepath.Base(f))
		}
		if rest := len(names) - 3; rest > 1 {
			names = append(names[:3], fmt.Sprintf("%d more", rest))
		}
		return strings.Join(names, ", ")
	}
	is, its := "is", "its"
	if len(distinct(t.gone)) > 1 {
		is, its = "are", "their"
	}
	s.Notice(fmt.Sprintf("%s of a library %s gone, and one of these new files may have %s code, but isn't compiled so far: %s. If so, the library needs a build", list(t.gone), is, its, list(t.left)))
}

// likely divides the files by whether their text has a name of a source.
func likely(u *unit, files []string) (with, others []string) {
	words := map[string]bool{}
	if u.last.file != nil {
		for _, n := range ownNames(u.last.file, u.Source) {
			words[spelled(bare(n))] = true
		}
	}
	for _, f := range files {
		if compdb.Dialect(f) != compdb.Dialect(u.Source) {
			continue
		}
		text, _ := os.ReadFile(f)
		if slices.ContainsFunc(named.FindAll(text, -1), func(w []byte) bool { return words[string(w)] }) {
			with = append(with, f)
		} else {
			others = append(others, f)
		}
	}
	return with, others
}

// spelled returns how the source spells the last part of a symbol's name, or "" if it isn't clear.
func spelled(name string) (last string) {
	rest, ok := strings.CutPrefix(name, "_Z")
	if !ok {
		return name
	}
	for rest = strings.TrimLeft(rest, "LNKVrTG"); rest != ""; rest = strings.TrimPrefix(rest, "L") {
		size, at := 0, 0
		for ; at < len(rest) && rest[at] >= '0' && rest[at] <= '9'; at++ {
			size = size*10 + int(rest[at]-'0')
		}
		if at == 0 || size == 0 || size > len(rest)-at {
			break
		}
		last, rest = rest[at:at+size], rest[at+size:]
	}
	if strings.HasPrefix(last, "_GLOBAL__N_") {
		return ""
	}
	return last
}

func (s *Session) standIn(u *unit, source string) *unit {
	e := u.Entry.For(source)
	e.Join(s.entries)
	return &unit{Entry: e, key: e.Key(), lib: true}
}

// dropped reports whether the next build of a library will do without a source that it has.
func (s *Session) dropped(source string) bool {
	return missing(source) || s.around.first[source] != nil && s.around.listed[source] == nil
}

// renamed says what a source that is gone has in another one now, if that isn't the same as
// what the library was built with.
func (m *module) renamed(source string, u *unit) (why []string) {
	was, now := m.prog.Objects[source], u.last.file
	at, same := filepath.Base(u.Source), ownNames(now, u.Source)
	if was != nil {
		same = inBoth(was, source, now, u.Source)
	}
	differs := func(n string) bool {
		a, b := was.Defs[n], now.Defs[n]
		return b.Atom != nil && a != nil && a.Atom != nil && was.Fingerprint(a.Atom) != now.Fingerprint(b.Atom)
	}
	for _, n := range same {
		if now.Defs[n].Global && (was == nil && m.prog.Globals[n] != nil || was != nil && differs(n)) {
			why = append(why, fmt.Sprintf("%s is in %s now, and only a build can add a file to a library", n, at))
		}
	}
	if len(same) == 0 || len(why) > 0 || was == nil {
		return why
	}
	for _, n := range slices.Sorted(maps.Keys(now.Defs)) {
		if !obj.IsStartup(n) && differs(n) {
			why = append(why, fmt.Sprintf("%s changed in %s, and only a build can add a file to a library", n, at))
		}
	}
	if len(why) == 0 && !slices.Equal(startup(was), startup(now)) {
		why = append(why, fmt.Sprintf("what %s does at startup changed, and only a build can add a file to a library", at))
	}
	return why
}

// ownNames returns what a source defines itself, without its headers: what other files can
// use, or if there is nothing, the rest.
func ownNames(f *obj.File, source string) []string {
	var out, own []string
	for n, d := range f.Defs {
		here := filepath.Base(f.Places[n].File) == filepath.Base(source)
		switch {
		case d.Atom == nil || obj.IsStartup(n) || obj.IsPart(n) || library.MatchString(bare(n)):
		case !here && (d.Weak || !d.Global && d.Atom.Kind == obj.Text):
		case d.Global:
			out = append(out, n)
		default:
			own = append(own, n)
		}
	}
	if len(out) == 0 {
		out = own
	}
	slices.Sort(out)
	return out
}

// inBoth returns what two sources both define. If there is something, one may be the other
// with a new name.
func inBoth(was *obj.File, source string, now *obj.File, other string) []string {
	old := ownNames(was, source)
	return slices.DeleteFunc(ownNames(now, other), func(n string) bool { return !slices.Contains(old, n) })
}

// startup returns the fingerprints of what sets up a file's variables.
func startup(f *obj.File) (out []string) {
	for _, a := range f.Atoms {
		if a.Kind == obj.Init {
			out = append(out, f.Fingerprint(a))
		}
	}
	slices.Sort(out)
	return out
}

// follow leads loops that still run old code to the new one, now that the
// patches are live. saved means that the sources changed.
func (s *Session) follow(mods []*module, patches []*link.Patch, res *Result, saved bool) error {
	s.settled()
	s.Retry()
	s.release()
	var redirects []link.Redirect
	for _, p := range patches {
		redirects = append(append(redirects, p.Redirects...), p.Originals...)
	}
	t0 := time.Now()
	s.moveLoops(res, redirects)
	res.Notes = append(res.Notes, s.gates.exposed()...)
	res.Load += time.Since(t0)
	if res.Stays != "" {
		res.Patched = slices.DeleteFunc(res.Patched, func(n string) bool { return n == res.Stays })
		res.funcs = slices.DeleteFunc(res.funcs, func(at uint64) bool { return at == s.main() })
	}
	err := s.tune(mods, patches, res)
	s.note(mods, patches, res.Stays, saved)
	return cmp.Or(err, s.partly(), s.needed(res))
}

// partly asks for a restart if the program has only a part of a change.
func (s *Session) partly() error {
	if !s.Conn.Partly() {
		return nil
	}
	return &link.Restart{Reasons: []string{agent.ErrPartly.Error()}}
}

// readable is for an error from the linker.
func readable(err error) error {
	var re *link.Restart
	if errors.As(err, &re) {
		if slices.Contains(re.Reasons, agent.ErrClosed.Error()) {
			return agent.ErrClosed
		}
		re.Reasons = distinct(demangle(strings.Split(strings.Join(re.Reasons, "\n"), "\n")))
	}
	return err
}

// distinct leaves out what is there already: different symbols can have the same readable name.
func distinct(list []string) (out []string) {
	for _, s := range list {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// change makes the patches of all modules live at once, with the program's
// hooks around it, and calls live as soon as they are. units has what the new
// code of each part comes from. Unless hotcraft joined the program, a thread
// that loads a library is waiting, so no hook may run then, and nothing waits
// for hotcraft_frame().
func (s *Session) change(mods []*module, patches []*link.Patch, units map[*part]*unit, res *Result, carried carry, run bool, live func()) (err error) {
	res.Stays, res.Why = "", nil
	if err := s.partly(); err != nil {
		return err
	}
	defer func() {
		if errors.Is(err, agent.ErrPartly) {
			err = s.partly()
		}
		err = forbidden(err)
		for _, f := range s.replaced {
			f.next = nil
		}
	}()
	if why, err := s.strangers(mods, patches); err != nil {
		return err
	} else if len(why) > 0 {
		return &link.Restart{Reasons: demangle(why)}
	}
	if why := s.unset(mods, patches); len(why) > 0 {
		return &link.Restart{Reasons: demangle(why)}
	}
	for i, m := range mods {
		if patches[i].Unwind == 0 {
			continue
		}
		if who, bad := s.Conn.NoUnwinder(m.at.From); bad {
			return &link.Restart{Reasons: []string{filepath.Base(who) + " has its own copy of the code that handles exceptions, and hcc can't find __register_frame in it: don't strip it, or link it without -static-libgcc"}}
		}
	}
	for i, m := range mods {
		if err := m.prog.Mark(patches[i]); err != nil {
			return err
		}
	}
	var names, added, fresh, kept, old, begun []string
	avoid := false
	for i, p := range patches {
		if mods[i] != s.exe {
			old = append(old, p.Kept...)
		}
		names, added, fresh, kept = append(names, p.Names()...), append(added, p.Added...), append(fresh, p.Fresh...), append(kept, p.Kept...)
		begun, avoid = append(begun, p.Begun...), avoid || len(p.Avoid) > 0
	}
	if avoid {
		for _, m := range mods {
			if f := m.im.OwnStacks(); f != "" {
				return &link.Restart{Reasons: []string{"the program has stacks of its own (" + f + "), so hcc can't see which functions are running"}}
			}
		}
	}
	if len(names) > 0 {
		if err := s.unwatch(); err != nil {
			return err
		}
	}
	if err := s.gate(mods, patches); err != nil {
		return err
	}
	for i, m := range mods {
		s.prepare(m, patches[i], units)
		for _, r := range slices.Concat(patches[i].Redirects, patches[i].Originals) {
			if err := s.stays(r); err != nil {
				res.Stays, res.Why = demangle([]string{r.Name})[0], err
			}
		}
	}
	if err := s.lastStop(); err != nil {
		return err
	}
	if err := s.needed(res); err != nil {
		return err
	}
	if why, err := s.longer(mods, patches); err != nil {
		return err
	} else if len(why) > 0 {
		return &link.Restart{Reasons: demangle(why)}
	}
	if held, err := s.holders(patches, res.Stays != ""); err != nil {
		return err
	} else if len(held) > 0 {
		return &link.Restart{Reasons: demangle(held)}
	}
	unique := func(names []string) []string {
		slices.Sort(names)
		return demangle(slices.Compact(names))
	}
	if len(fresh) > 0 && !run {
		return &link.Restart{Reasons: []string{"the new global " + strings.Join(unique(fresh), ", ") + " can't be set up while a library is loaded"}}
	}
	about := about{types: carried.names}
	about.functions = slices.DeleteFunc(unique(names), func(n string) bool { return n == res.Stays })
	hooked := run && len(names)+len(carried.names) > 0
	was, err := s.live()
	if err != nil {
		return err
	}
	if err := s.agree(1); err != nil {
		return err
	}
	if hooked || len(fresh) > 0 {
		if err := s.wait(); err != nil {
			return err
		}
	}
	for i, p := range patches {
		if p.Stays && !mods[i].prog.Kept {
			if ok, err := s.Conn.Keep(mods[i].at.From); err != nil || !ok {
				return cmp.Or(err, agent.ErrClosed)
			}
			mods[i].prog.Kept = true
		}
	}
	if err := s.write(mods, patches, res); err != nil {
		return err
	}
	if hooked {
		if about.old, err = s.oldCode(patches, carried); err != nil {
			return err
		}
		if err := s.leavesBehind(patches, false); err != nil {
			return err
		}
	}
	if err := s.agree(2); err != nil {
		return err
	}
	if hooked {
		defer func() {
			s.hooks.later = nil
			s.mark(true, nil, false)
		}()
		if err := errors.Join(s.tell(about), s.mark(true, was, true)); err != nil {
			return err
		}
		if err = s.runHooks(before, was, false); err != nil && !errors.Is(err, agent.ErrClosed) {
			return err
		}
		s.hooks.later = was
	}
	if err == nil {
		err = s.leavesBehind(patches, true)
	}
	if err == nil {
		s.only = alone(patches, about.old != nil)
		err = s.load(mods, patches, res, about.old)
	}
	if err != nil {
		if hooked {
			err = errors.Join(err, s.runHooks(after, was, true))
		}
		return err
	}
	for i, p := range patches {
		p.Commit()
		if m := mods[i]; !m.prog.Lasting && (len(p.Kept) > 0 || s.dated[m.path] != nil) {
			if s.dated == nil {
				s.dated = map[string]*module{}
			}
			s.dated[m.path] = m
		}
		if len(p.Names()) > 0 && mods[i] != s.exe {
			res.Libraries = append(res.Libraries, mods[i].name())
		}
		for b, u := range units {
			if t := u.saved(); b.in == mods[i] && len(p.Redirects) > 0 && t.After(mods[i].saved) {
				mods[i].saved = t
			}
		}
	}
	live()
	s.old.add(patches)
	res.Patched, res.Added, res.Fresh, res.Kept, res.Old = about.functions, unique(added), unique(fresh), unique(kept), unique(old)
	res.Begun = unique(begun)
	for i, p := range patches {
		for _, r := range p.Waiting {
			if s.resumes == nil {
				s.resumes = map[uint64]*function{}
			}
			s.resumes[r.At] = &function{in: mods[i], name: r.Name, source: r.Source, at: r.At, from: r.At, to: r.At + r.Size, patched: s.added(r.At), old: true}
		}
	}
	res.Filling = append(res.Filling, s.filling()...)
	// A library that is closed from here on doesn't matter.
	if err := s.arm(); err != nil && !errors.Is(err, agent.ErrClosed) {
		return err
	}
	is, err := s.live()
	if err != nil {
		return err
	}
	res.Notes = append(changedHooks(was, is), carried.notes...)
	if hooked {
		s.mark(true, is, false) // if this fails, the program has ended
		err := s.runHooks(after, is, false)
		if errors.As(err, new(*HookEnded)) {
			return err
		} else if err != nil && !errors.Is(err, agent.ErrClosed) {
			res.Notes = append(res.Notes, err.Error())
		}
	}
	return nil
}

// remember notes for the next hcc what has new code.
func (s *Session) remember(m *module, p *link.Patch) {
	if names := p.Names(); len(names) == 0 {
		return
	} else if m == s.exe {
		s.memo.Add(demangle(names))
	} else {
		s.memo.AddLibrary(m.path)
	}
}

// load lets the old functions jump to those of the patches, all in one stop.
func (s *Session) load(mods []*module, patches []*link.Patch, res *Result, old *oldCode) (err error) {
	t0 := time.Now()
	defer func() { res.Load += time.Since(t0) }()
	var jumps, back []link.Redirect
	var pairs [][2]uint64
	var avoid []link.Span
	var news []*link.Patch
	for _, p := range patches {
		if len(p.Fresh) == 0 {
			news = append(news, p)
		}
		for _, r := range p.Redirects {
			jumps, pairs = append(jumps, r), append(pairs, [2]uint64{r.At, r.To})
		}
		back, avoid = append(back, p.Originals...), append(avoid, p.Avoid...)
	}
	s.introduce()
	known := len(s.objects)
	s.news = news
	if len(pairs)+len(back) == 0 {
		return nil
	}
	if s.Debugged() {
		s.introduce() // before a call of the new code can miss a breakpoint
	}
	empty := codes(avoid)
	if len(empty) > 0 {
		empty = append(empty, s.counting()...)
	}
	s.needs = map[uint64][]uint64{}
	for i, p := range patches {
		uses := append([]uint64{mods[i].at.From}, mods[i].needs...)
		for _, r := range slices.Concat(p.Redirects, p.Originals) {
			s.needs[r.At] = uses
		}
	}
	defer func() { s.needs, s.only, s.fits = nil, "", nil }()
	s.since = s.Conn.Forks.Count()
	replace := func(old *agent.Avoid) (time.Duration, error) {
		return s.jump(pairs, back, old, empty...)
	}
	memo := s.memo
	for i, p := range patches {
		s.remember(mods[i], p)
	}
	if old != nil {
		res.Stopped, err = without(old, replace)
	} else {
		res.Stopped, err = replace(nil)
	}
	if err != nil {
		s.memo = memo
		s.retract(known)
		return inUse(avoid, err)
	}
	res.Jumps, res.Signals = pairs, s.fallback
	if before, err := s.Conn.CrashedBefore(); err == nil {
		for _, c := range before {
			if s.basis != nil {
				s.basis.crashed = append(s.basis.crashed, crashedIn{c, s.functions(places(c))}) // Learn has to know this patch
				continue
			}
			s.early = append(s.early, s.describe(crashedIn{raw: c}))
		}
	}
	for _, r := range append(jumps, back...) {
		s.replace(r, res.Stays != "" && r.At == s.main())
		res.funcs = append(res.funcs, r.At)
	}
	return nil
}

// write puts patches into the program's memory and sets up their new globals.
func (s *Session) write(mods []*module, patches []*link.Patch, res *Result) error {
	t0 := time.Now()
	defer func() { res.Load = time.Since(t0) }()
	for i, p := range patches {
		if err := s.writeOne(p); err != nil {
			return err
		}
		if len(p.Inits) > 0 {
			s.describePatch(p) // these stay, also if nothing is patched in the end
			s.starting = append(s.starting, starting{mods[i], p})
			s.adopt(p)
		}
	}
	return s.started()
}

func (s *Session) warnOfUnwinders() {
	for _, path := range s.Conn.OldUnwinders() {
		if s.unwound[path] || s.Warn == nil {
			continue
		}
		if s.unwound == nil {
			s.unwound = map[string]bool{}
		}
		s.unwound[path] = true
		s.Warn(filepath.Base(path) + " seems to bring its own exception handling: an exception that it throws through patched code would end the program")
	}
}

func (s *Session) writeOne(p *link.Patch) error {
	p.Spend()
	if len(p.Data) > 0 {
		if err := s.Conn.Write(p.DataAddr, p.Data, false); err != nil {
			return err
		}
	}
	if len(p.Code) > 0 {
		if err := s.nameForReports(p); err != nil {
			return err
		}
		if err := s.Conn.Write(p.CodeAddr, p.Code, true); err != nil {
			return err
		}
		s.nameForPerf(p)
	}
	if p.Unwind != 0 {
		if err := s.Conn.RegisterUnwind(p.Unwind, p.UnwindLen, p.CodeAddr); err != nil {
			return err
		}
		s.warnOfUnwinders()
	}
	var frames []pause.Frame
	for _, f := range p.Frames {
		frames = append(frames, pause.Frame{From: f.From, To: f.To, Record: f.Record})
	}
	s.frames = append(s.frames, frames...)
	if s.pauser != nil {
		s.pauser.Learn(frames)
	}
	s.Conn.Forks.Learn(frames)
	for _, t := range p.ThreadLocals {
		if err := s.Conn.ThreadLocal(t.Offset, t.Addr, t.Size); err != nil {
			return err
		}
	}
	return nil
}

func mixed(name string) string {
	what, class := strings.CutPrefix(name, "class ")
	if !class {
		what = "static variables like " + name
	}
	return "there are several " + what + ", and it isn't clear which is which now"
}

// withoutTemplates leaves out alias templates that nobody changed. gcc names each
// without its arguments, so other uses look like another meaning.
func (s *Session) withoutTemplates(p *part, names []string) []string {
	var texts []string
	var restated map[string]bool
	return slices.DeleteFunc(names, func(name string) bool {
		n, ok := strings.CutPrefix(name, "alias ")
		if !ok || strings.HasSuffix(n, ">") {
			return false
		}
		n = n[strings.LastIndex(n, ":")+1:]
		if p.declared != nil && p.next.declared != nil && !p.restated[n] {
			if restated == nil {
				restated = decl.Restated(p.declared, p.next.declared)
			}
			if t := p.next.declared.Template(n); t != "" && !restated[n] && (decl.Standard(t) || layout.OnlyMore(p.types[name], p.next.types[name])) {
				return true
			}
		}
		if s.disk == nil {
			return false
		}
		if texts == nil {
			texts = aliasTemplates(p.unit.files(), s.disk.version.changed)
		}
		return slices.Contains(texts, n)
	})
}

var (
	using    = regexp.MustCompile(`\b(?:using\s+(\w+)[^=;{}()]*=|typedef\b[^;{}]*\b(\w+)(?:\s*\[[^;]*\])?\s*;)`)
	template = regexp.MustCompile(`\btemplate\s*<[^;{}]*>\s*$`)
)

// aliasTemplates returns the names that only stand for templates in all files, none of
// which changed after that time.
func aliasTemplates(files []string, built int64) []string {
	is := map[string]bool{}
	for _, f := range files {
		text, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		old := versions([]string{f})[f].changed < built
		for _, m := range using.FindAllSubmatchIndex(text, -1) {
			if m[2] < 0 {
				is[string(text[m[4]:m[5]])] = false
				continue
			}
			n := string(text[m[2]:m[3]])
			was, known := is[n]
			is[n] = old && (was || !known) && template.Match(text[max(0, m[0]-1000):m[0]])
		}
	}
	return slices.DeleteFunc(slices.Collect(maps.Keys(is)), func(n string) bool { return !is[n] })
}

// longer lists the arrays of a file that only have another number of elements now.
func (p *part) longer() []string { return layout.Longer(p.types, p.next.types) }

func changedTypes(names []string, old, new layout.Types, carried map[string]bool) []string {
	var out []string
	moved := func(n string) string {
		if why := layout.Renumbered(old[n], new[n], true); why != "" && !strings.Contains(old[n]+new[n], "\n") {
			return ": " + why
		}
		return ""
	}
	for _, n := range names {
		if carried[n] || strings.HasPrefix(n, "function ") {
			continue
		}
		r := "the layout of " + n + " changed"
		if v, ok := strings.CutPrefix(n, "blocks of "); ok {
			r = mixed(v)
		} else if old[n] != "" && layout.Unclear(n, old[n], new[n]) {
			v := n
			for _, what := range []string{"variable ", "kind of ", "enum of ", "enum ", "alias "} {
				v = strings.TrimPrefix(v, what)
			}
			r = "there are several " + v + ", and one was added or removed"
		} else if v, ok := strings.CutPrefix(n, "variable "); ok {
			r = "the type of " + v + " changed"
		} else if v, ok := strings.CutPrefix(n, "kind of "); ok {
			r = v + " got or lost a destructor or copy constructor, which changes how functions pass its objects"
		} else if v, ok := strings.CutPrefix(n, "enum of "); ok {
			r = "the values of the enum of " + v + " changed" + moved(n)
		} else if v, ok := strings.CutPrefix(n, "enum "); ok {
			r = "the program has variables of enum " + v + ", and its values changed" + moved(n)
		} else if v, ok := strings.CutPrefix(n, "alias "); ok {
			r = v + " stands for another type now" + layout.Stands(old[n], new[n])
		} else if v, ok := strings.CutPrefix(n, "lambda "); ok {
			if runtime.GOOS == "darwin" && strings.HasPrefix(v, "_Z") {
				v = "_" + v // c++filt expects the symbol, not the C++ name
			}
			r = "the captures of a lambda changed: " + v
		}
		out = append(out, r)
	}
	return out
}
