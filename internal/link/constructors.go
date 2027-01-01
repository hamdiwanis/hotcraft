package link

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/x86"
)

const startupChanged = "code that runs at startup changed (a global's constructor or initial value)"

// Apart is the init_priority of the first new global that is compiled apart.
const Apart = 60001

// runs returns the keys of what a file runs at startup, or nil if that
// can't be told apart.
func runs(f *obj.File) map[string]bool {
	fns, ok := f.Starts()
	if !ok {
		return nil
	}
	out := map[string]bool{}
	for _, a := range fns {
		out[f.StartKey(a)] = true
	}
	return out
}

// Unsplit returns the new variables whose startup code is in one function with
// code that already ran. gcc makes only one function for each file, unless
// variables have an init_priority.
func (p *Program) Unsplit(c Change) []string {
	ran, old := p.ran[c.Source], p.Objects[c.Source]
	fns, ok := c.New.Starts()
	if ran == nil || old == nil || !ok || !c.New.Merged() {
		return nil
	}
	was := map[string]bool{}
	before, _ := old.Starts()
	for _, a := range before {
		for _, v := range setUp(old, a) {
			was[v.Name()] = true
		}
	}
	var out []string
	for _, a := range fns {
		if ran[c.New.StartKey(a)] || !obj.IsStartup(a.Name()) {
			continue
		}
		var new []string
		for _, v := range setUp(c.New, a) {
			if !was[v.Name()] {
				new = append(new, v.Name())
			}
		}
		if len(new) < len(setUp(c.New, a)) {
			out = append(out, new...)
		}
	}
	return out
}

// parts returns a startup function and those that it calls.
func parts(a *obj.Atom) []*obj.Atom {
	out := []*obj.Atom{a}
	for _, r := range a.Relocs {
		if t := r.Sym.Atom; t != nil && t != a && t.Kind == obj.Text && obj.IsStartup(t.Name()) {
			out = append(out, parts(t)...)
		}
	}
	return out
}

// setUp returns the variables that a startup function refers to.
func setUp(f *obj.File, a *obj.Atom) []*obj.Atom {
	var out []*obj.Atom
	for _, r := range a.Relocs {
		t := r.Sym.Atom
		switch {
		case t == nil || t == a:
		case t.Kind == obj.Text && a.Calls(r) && (obj.IsStartup(t.Name()) || isBox(t.Name())):
			for _, v := range setUp(f, t) {
				if !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
		case (t.Kind == obj.Data || t.Kind == obj.BSS || t.Kind == obj.ROData && isBox(a.Name())) &&
			t.Name() != "" && !isGuard(t.Name()) && !isBox(t.Name()) && !slices.Contains(out, t):
			out = append(out, t)
		}
	}
	return out
}

func isGuard(name string) bool {
	return strings.HasPrefix(strings.TrimLeft(name, "_"), "ZGV") || strings.HasSuffix(name, "in_chrg")
}

// isBox reports whether a name is from the code that compiles a global apart.
func isBox(name string) bool { return strings.Contains(name, "hotcraft_box") }

// startup looks for new globals that need code to set them up. Everything
// else that a file does at startup must have been done.
func (l *linker) startup(c Change) {
	f, old, ran := c.New, l.Objects[c.Source], l.hasRun(c.Source)
	fns, ok := f.Starts()
	if known := l.ran[c.Source] != nil; !ok || old != nil && !known {
		if old == nil || known || !slices.Equal(old.Startup(), f.Startup()) {
			l.reason(startupChanged)
		}
		return
	}
	if old != nil && !sameOrder(old, f) {
		l.reason("the order in which globals are set up changed")
	}
	if old == nil {
		old = &obj.File{}
	}
	added := func(now, was []string, why string) {
		for _, n := range now {
			if !slices.Contains(was, n) {
				l.reason(why, n)
			}
		}
	}
	added(f.Elsewhere(), old.Elsewhere(), "a function that runs at startup was added: %s")
	added(f.Exits(), old.Exits(), "a function that runs at exit was added: %s")
	added(old.Exits(), f.Exits(), "%s still runs at exit")
	var add []*obj.Atom
	for _, a := range fns {
		if !ran[f.StartKey(a)] {
			add = append(add, a)
		}
	}
	if len(add) > 0 && c.Why != "" {
		l.reason("%s", c.Why)
		return
	}
	if len(add) > 0 && c.Apart != nil {
		if fns, ok = c.Apart.Starts(); !ok {
			l.reason(startupChanged)
			return
		}
		add, f = nil, c.Apart
		for _, a := range fns {
			switch at := f.Priority(a); {
			case ran[f.StartKey(a)]:
			case at >= Apart && at < Apart+100:
				add = append(add, a)
			default: // another global changed, or this gcc has one function for all priorities
				l.reason(startupChanged)
				return
			}
		}
		l.apart[f] = c.New
		for _, a := range add {
			if v := folded(f, c.New, a); v != "" {
				l.reason("the new global %s can't be set up apart from the file's others: it is const, and they use it", v)
				return
			}
		}
	}
	for _, a := range add {
		if !obj.IsStartup(a.Name()) {
			l.reason("a function that runs at startup was added: %s", a.Name())
		} else if !l.guarded(f, a) {
			l.inits = append(l.inits, l.load(f, c.Source, a))
		}
	}
	l.patch.keeps = append(l.patch.keeps, func() {
		if l.ran[c.Source] == nil {
			l.ran[c.Source] = map[string]bool{}
		}
		maps.Copy(l.ran[c.Source], runs(c.New))
		if c.Apart != nil {
			maps.Copy(l.ran[c.Source], runs(c.Apart))
		}
	})
}

// isSpent reports whether only code calls a function that has run at startup: a
// change to it would have no effect.
func (l *linker) isSpent(f *obj.File, a *obj.Atom) bool {
	if l.spent[f] == nil {
		l.spent[f] = l.findSpent(f)
	}
	return l.spent[f][a]
}

func (l *linker) findSpent(f *obj.File) map[*obj.Atom]bool {
	out, startup := map[*obj.Atom]bool{}, map[*obj.Atom]bool{}
	var todo []*obj.Atom
	calls := func(a *obj.Atom, r obj.Reloc) bool {
		return a.Calls(r) || a.Kind == obj.Init && !a.AtExit()
	}
	for _, a := range f.Atoms {
		if a.Kind == obj.Text && obj.IsStartup(a.Name()) || a.Kind == obj.Init && !a.AtExit() {
			startup[a] = true
			todo = append(todo, a)
		}
	}
	for ; len(todo) > 0; todo = todo[1:] {
		for _, r := range todo[0].Relocs {
			t := r.Sym.Atom
			if t == nil || t.Kind != obj.Text || out[t] || startup[t] || !calls(todo[0], r) || slices.ContainsFunc(t.Names, func(s *obj.Sym) bool { return s.Global }) {
				continue
			}
			out[t] = true
			todo = append(todo, t)
		}
	}
	for _, pl := range l.inits {
		for todo := []*obj.Atom{pl.atom}; len(todo) > 0; todo = todo[1:] {
			for _, r := range todo[0].Relocs {
				if t := r.Sym.Atom; t != nil && obj.IsStartup(t.Name()) && todo[0].Calls(r) {
					todo = append(todo, t)
				} else if t != nil {
					delete(out, l.main(pl.file, t))
				}
			}
		}
	}
	for n := -1; n != len(out); {
		n = len(out)
		for _, a := range f.Atoms {
			for _, r := range a.Relocs {
				if r.Sym.Atom != a && (!out[a] && !startup[a] || !calls(a, r)) {
					delete(out, r.Sym.Atom)
				}
			}
		}
	}
	return out
}

// setsUp returns the functions that a file's startup code uses.
func (l *linker) setsUp(f *obj.File) map[*obj.Atom]bool {
	if out := l.begins[f]; out != nil {
		return out
	}
	out := map[*obj.Atom]bool{}
	var todo []*obj.Atom
	for _, a := range f.Atoms {
		if a.Kind == obj.Text && obj.IsStartup(a.Name()) || a.Kind == obj.Init && !a.AtExit() {
			todo = append(todo, a)
		}
	}
	for ; len(todo) > 0; todo = todo[1:] {
		for _, r := range todo[0].Relocs {
			if t := r.Sym.Atom; t != nil && !out[t] {
				out[t] = true
				todo = append(todo, t)
			}
		}
	}
	l.begins[f] = out
	return out
}

// folded returns the constant that a function of the file apart sets up, if
// other code from there uses it. The compiler has put a 0 in its place.
func folded(apart, main *obj.File, a *obj.Atom) string {
	for _, v := range setUp(apart, a) {
		m := main.Defs[v.Name()]
		if v.Kind != obj.ROData || m == nil {
			continue
		}
		uses := 0
		for _, b := range main.Atoms {
			if s := apart.Defs[b.Name()]; b.Kind != obj.Text || s != nil && s.Atom != nil && !obj.IsStartup(b.Name()) {
				continue
			}
			for _, r := range b.Relocs {
				if r.Sym.Atom == m.Atom && r.Kind != obj.Page21 { // another reference has the rest of its address
					uses++
				}
			}
		}
		if uses > 1 {
			return v.Name()
		}
	}
	return ""
}

// sameOrder reports whether what two versions of a file both run at startup
// comes in the same order.
func sameOrder(a, b *obj.File) bool {
	order := func(f, other *obj.File) []string {
		var out []string
		has := runs(other)
		fns, _ := f.Starts()
		for _, a := range fns {
			if k := f.StartKey(a); has[k] {
				out = append(out, k)
			}
		}
		return out
	}
	return slices.Equal(order(a, b), order(b, a))
}

// guarded reports whether a startup function would do nothing: it only sets
// up inline variables that the program has from another file.
func (l *linker) guarded(f *obj.File, a *obj.Atom) bool {
	vars := setUp(f, a)
	for _, v := range vars {
		if !l.lives(v.Names[0]) || !l.lives(f.Defs[guardOf(v.Name())]) {
			return false
		}
	}
	return len(vars) > 0
}

func (l *linker) lives(s *obj.Sym) bool {
	if s == nil {
		return false
	} else if l.Globals[s.Name] != nil {
		return true
	} else if !visible(s) || !s.Weak {
		return false
	}
	k, _, _, err := l.living(s)
	return k != nil && err == nil
}

// checkInits refuses new globals that can't be set up while the program runs.
func (l *linker) checkInits(changed map[*Known]bool) {
	if len(l.inits) > 0 {
		l.patch.keeps = append(l.patch.keeps, func() {
			for _, c := range l.changes {
				if l.objects[c.Source] != nil {
					l.arrived(c)
				}
			}
			for _, src := range l.patch.Joined {
				l.arrived(Change{Source: src, New: l.shelf[src]})
			}
		})
	}
	for i, pl := range l.inits {
		later := map[*obj.Atom]bool{}
		note := func(p *linker, inits []*place) {
			for _, o := range inits {
				for _, v := range setUp(o.file, o.atom) {
					later[p.main(o.file, v)] = p != l || o.source != pl.source
				}
			}
		}
		note(l, l.inits[i+1:])
		for _, p := range l.peers {
			if p.index > l.index {
				note(p, p.inits)
			}
		}
		var new []string
		for _, v := range setUp(pl.file, pl.atom) {
			if l.was(pl.source, l.main(pl.file, v)) == nil {
				new = append(new, v.Name())
			}
		}
		if len(new) == 0 {
			l.reason(startupChanged)
			continue
		}
		if len(l.moved) > 0 {
			with := "a changed constant or new parameters"
			if l.carry {
				with = "a new layout"
			}
			l.reason("the new global %s can't be set up together with %s: add it in a save of its own", strings.Join(new, ", "), with)
			continue
		}
		t := &trace{changed: changed, later: later, code: map[*obj.Atom]bool{}, data: map[*obj.Atom]bool{}}
		if why := t.run(node{l, pl.file, pl.source, pl.atom, 0}); why != "" {
			l.reason("the new global %s can't be set up while the program runs: %s", strings.Join(new, ", "), why)
			continue
		}
		for _, n := range new {
			if !slices.Contains(l.patch.Fresh, n) {
				l.patch.Fresh = append(l.patch.Fresh, n)
			}
		}
	}
}

// main returns the atom that stands for one of a file that was compiled again
// to set up a new global: only the startup code is taken from there.
func (l *linker) main(f *obj.File, a *obj.Atom) *obj.Atom {
	if m := l.apart[f]; m != nil && a.Name() != "" && !obj.IsStartup(a.Name()) {
		if s := m.Defs[a.Name()]; s != nil && s.Atom != nil {
			return s.Atom
		}
	}
	return a
}

// A trace follows the code that sets up a new global. It runs next to the
// program's threads, so it must not touch what they use, and before the jumps
// to changed functions are written.
type trace struct {
	changed map[*Known]bool
	later   map[*obj.Atom]bool // variables of other files that are set up after it
	code    map[*obj.Atom]bool
	data    map[*obj.Atom]bool // whether a library may call what it points to
	todo    []node
	held    []node // functions that run only if something calls through a pointer
	through bool   // something does
	why     string
}

type node struct {
	in     *linker
	file   *obj.File
	source string
	atom   *obj.Atom
	depth  int
}

func (t *trace) run(n node) string {
	t.todo = []node{n}
	for len(t.todo) > 0 && t.why == "" {
		n := t.todo[0]
		t.todo = t.todo[1:]
		if !t.code[n.atom] {
			t.code[n.atom] = true
			t.function(n)
		}
		if len(t.todo) == 0 && t.through {
			t.todo, t.held = t.held, nil
		}
	}
	return t.why
}

func (t *trace) function(n node) {
	name := n.atom.Name()
	// clang can compile the library's code in another way after an edit
	// elsewhere. The program's copy does the same.
	if k := n.in.find(n.source, n.atom); k != nil && t.changed[k] && (n.depth != 1 || destructor.MatchString(name)) && !mangle.Library(name) {
		t.why = "it uses " + name + ", which changed too; save them one after the other"
		return
	}
	if n.depth == 0 {
		n.in.once[n.atom] = true
	}
	t.through = t.through || indirect(n.atom, n.in.JumpSize == 4)
	loud := false
	for _, r := range n.atom.Relocs {
		if _, ok := t.target(n, r.Sym); !ok && n.atom.Calls(r) && !quiet.MatchString(strings.TrimLeft(r.Sym.Name, "_")) {
			loud = true
		}
	}
	for _, r := range n.atom.Relocs {
		to, ok := t.target(n, r.Sym)
		switch {
		case !ok:
		case to.atom.Kind != obj.Text:
			t.variable(to, loud)
		case n.atom.Calls(r):
			if to.depth = n.depth; !obj.IsStartup(to.atom.Name()) && !isBox(to.atom.Name()) {
				to.depth++
			}
			t.todo = append(t.todo, to)
		default:
			t.pointer(to, loud)
		}
	}
}

// pointer notes a function whose address is taken. Destructors only run at
// exit.
func (t *trace) pointer(n node, loud bool) {
	n.depth = 2
	switch {
	case obj.IsStartup(n.atom.Name()) || destructor.MatchString(n.atom.Name()):
	case loud:
		t.todo = append(t.todo, n)
	default:
		t.held = append(t.held, n)
	}
}

func (t *trace) variable(n node, loud bool) {
	name := n.atom.Name()
	if obj.IsTypeInfo(name) || isGuard(name) {
		return
	}
	if was, ok := t.data[n.atom]; ok && (was || !loud) {
		return
	}
	if n.atom.Kind != obj.ROData && (n.in.find(n.source, n.atom) != nil && !n.in.steady(n.source, name) || n.in.absent[n.source][name]) {
		t.why = "it uses " + name + ", which the program may be using too"
		return
	}
	if t.later[n.atom] {
		t.why = "it uses " + name + ", which is new too; save them one after the other"
		return
	}
	if obj.IsVTable(name) {
		loud = t.derived(n)
	}
	t.data[n.atom] = loud
	for _, r := range n.atom.Relocs {
		if to, ok := t.target(n, r.Sym); !ok {
			continue
		} else if to.atom.Kind == obj.Text {
			t.pointer(to, loud)
		} else {
			t.variable(to, loud)
		}
	}
}

// derived reports whether a class has a base class from a library, which may
// call its virtual functions.
func (t *trace) derived(vtable node) bool {
	for _, r := range vtable.atom.Relocs {
		info, ok := t.target(vtable, r.Sym)
		if !ok || !obj.IsTypeInfo(info.atom.Name()) {
			continue
		}
		for _, r := range info.atom.Relocs {
			if _, ok := t.target(info, r.Sym); !ok && strings.HasPrefix(strings.TrimLeft(r.Sym.Name, "_"), "ZTI") {
				return true
			}
		}
	}
	return false
}

// target finds what a reference stands for in the program's sources. It is
// false for what only a library has.
func (t *trace) target(n node, s *obj.Sym) (node, bool) {
	if s.Atom != nil {
		a := n.in.main(n.file, s.Atom)
		if a != s.Atom {
			n.file = n.in.apart[n.file]
		}
		return node{n.in, n.file, n.source, a, 0}, true
	}
	modules := append([]*linker{n.in}, n.in.peers...)
	if k := n.in.Globals[s.Name]; k != nil && !n.in.own(k) {
		if p, _ := n.in.theirs(k, s.Name); p != nil {
			modules = append([]*linker{p}, modules...)
		}
	}
	for _, l := range modules {
		if f, src, d := l.defined(s.Name); d != nil && (l == n.in || !d.Hidden) {
			return node{l, f, src, d.Atom, 0}, true
		}
		for _, u := range l.Unsure {
			if u.File == nil {
				continue
			} else if d := u.File.Defs[s.Name]; d != nil && d.Global && d.Atom != nil {
				t.why = "it uses " + s.Name + ", which the program may have in another form"
			}
		}
	}
	return node{}, false
}

var destructor = regexp.MustCompile(`D[012]Ev$`)

// quiet are library functions that don't call back.
var quiet = regexp.MustCompile(`^(Zn|Zd|aarch64_|cxa_|Unwind_|stack_chk_fail|mem|str|ZNK?S[abs]|ZNK?St7__cxx1112basic_string|ZSt\d+__throw_)`)

// indirect reports whether code may call through a pointer.
func indirect(a *obj.Atom, arm bool) bool {
	if arm {
		for i := 0; i+4 <= len(a.Data); i += 4 {
			if in := le.Uint32(a.Data[i:]); in&0xfe1f0000 == 0xd61f0000 && in>>21&7 <= 1 {
				return true
			}
		}
		return false
	}
	for at := 0; at < len(a.Data); {
		in, ok := x86.Decode(a.Data[at:])
		if !ok {
			return true
		}
		if in.Kind == x86.CallAny || in.Kind == x86.JumpAny {
			place := uint64(at + in.Disp)
			if in.Disp == 0 || !slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Off == place && r.Kind == obj.GOTPCRel32 }) {
				return true
			}
		}
		at += in.Len
	}
	return false
}

// isThreadInit recognizes the function that sets up a file's thread-locals,
// when a thread first uses one.
func isThreadInit(a *obj.Atom) bool {
	for _, n := range a.Names {
		if s := strings.TrimLeft(n.Name, "_"); a.Kind == obj.Text && (s == "tls_init" || strings.HasPrefix(s, "ZTH")) {
			return true
		}
	}
	return false
}

// origin returns what a reference to an atom means.
func (l *linker) origin(pl *place, a *obj.Atom) (*place, *obj.Atom) {
	if m := l.main(pl.file, a); m != a {
		return &place{file: l.apart[pl.file], source: pl.source, atom: m}, m
	}
	return pl, a
}

// checkFirstUse refuses new code that would set up something the program
// has, and has changed since.
func (l *linker) checkFirstUse(pl *place) {
	a := pl.atom
	if l.whole != nil || l.find(pl.source, a) != nil {
		return
	}
	if isThreadInit(a) {
		l.checkThreadInit(pl, a)
	}
	if name, ok := guards(a.Name()); ok {
		for _, n := range name {
			k := cmp.Or(l.table(pl.source, false)[n], l.table(pl.source, true)[n])
			if k != nil && l.moved[k] == "" {
				l.reason("the initial value of %s has to be computed now, and would replace the current one", n)
			}
		}
	}
}

func (l *linker) checkThreadInit(pl *place, a *obj.Atom) {
	for _, r := range a.Relocs {
		t := r.Sym.Atom
		switch {
		case t == nil || t == a:
		case t.Kind == obj.Text && obj.IsStartup(t.Name()) && a.Calls(r):
			l.checkThreadInit(pl, t)
		case t.Kind == obj.TLS && !isGuard(t.Name()) && l.find(pl.source, t) != nil:
			l.reason("the code that sets up new thread-locals uses %s, which the program has already", t.Name())
		}
	}
}

var guard = regexp.MustCompile(`^(_+)ZGV(.*)$`)
var plainName = regexp.MustCompile(`^\d+([A-Za-z_]\w*)$`)

// guards returns the possible names of the variable that a guard is for.
func guards(name string) ([]string, bool) {
	m := guard.FindStringSubmatch(name)
	if m == nil {
		return nil, false
	}
	out := []string{m[1] + "Z" + m[2]}
	if p := plainName.FindStringSubmatch(m[2]); p != nil {
		out = append(out, m[1][1:]+p[1])
	}
	return out, true
}

// guardOf returns the name of an inline variable's guard.
func guardOf(name string) string {
	if n := strings.TrimLeft(name, "_"); strings.HasPrefix(n, "Z") && len(n) < len(name) {
		return strings.TrimSuffix(name, n) + "ZGV" + n[1:]
	}
	under := ""
	if runtime.GOOS == "darwin" {
		name, under = strings.TrimPrefix(name, "_"), "_"
	}
	return fmt.Sprintf("%s_ZGV%d%s", under, len(name), name)
}
