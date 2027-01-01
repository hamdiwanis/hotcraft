package link

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Unit is a source file that the program is linked from.
type Unit struct {
	Source  string
	Built   *obj.File // what the executable was linked from
	Latest  *obj.File
	Inlined bool     // the executable may have copies of its functions in their callers
	Keep    []string // functions to load although nothing calls them
}

// Held is a program that was started but hasn't begun: only its libraries
// have run.
type Held struct {
	Code     []Stretch // with its bytes
	Data     []Stretch
	Runtime  [][2]uint64 // code that uses nothing of the program
	Startup  []Entry     // in the order they run
	Exports  map[string]bool
	Imports  map[string]bool
	Mentions func(name string) (bool, error) // whether a library refers to a name
	Read     func(addr, n uint64) ([]byte, error)
	Threads  Threads
	Exact    bool // the sizes of variables don't include padding
}

// Threads is free room that every thread has a copy of.
type Threads struct {
	Offset uint64 // from the thread pointer
	Image  uint64 // where new threads get their copy from
	Here   uint64 // the copy of the only thread there is
	Size   uint64
	Module uint64 // the number for __tls_get_addr of the library that has it
	Base   uint64 // where that library's thread-locals begin, from the thread pointer
}

type Stretch struct {
	Name  string
	Addr  uint64
	Bytes []byte
}

// Entry is a function that runs before main.
type Entry struct {
	Addr uint64
	Name string
}

// Compiler reports whether it comes with the compiler.
func (e Entry) Compiler() bool {
	return slices.Contains([]string{"frame_dummy", "init_have_lse_atomics", "init_have_sme", "__init_cpu_features", "__cpu_indicator_init"}, e.Name)
}

// Write is new content for a place in the program itself.
type Write struct {
	Addr uint64
	Data []byte
}

// state says where the program finds a function or variable after the restart.
type state uint8

const (
	kept   state = iota // in the executable, as it is
	stays               // at its old address, with new code or content
	placed              // at a new address
)

// item is a function or variable of the latest objects: of several copies of
// an inline one, the copy that a linker takes.
type item struct {
	a      *obj.Atom
	unit   int
	names  []*obj.Sym
	homes  []*Known  // where the executable has it
	was    *obj.Atom // what it has there
	uses   []*item
	users  []*item
	state  state
	entry  bool // runs at startup, and nothing else refers to it
	end    bool // or at the end
	odd    bool // several functions in one section
	ran    bool // before the program was held
	unsure bool // which copy a linker takes
}

type def struct {
	unit int
	sym  *obj.Sym
}

type whole struct {
	*linker
	held    *Held
	units   []Unit
	latest  map[string][]def
	built   map[string][]def
	defs    map[string]def // which of latest a linker takes
	items   map[*obj.Atom]*item
	inner   map[*obj.Atom][]*obj.Sym // names inside an atom, not at its start
	at      map[uint64][]*item       // by address in the executable
	alien   map[uint64]bool          // what other objects have there
	entries map[int][]*item          // startup functions by unit
	starts  map[int]bool             // units whose startup code is replaced
	queue   []*item
	locals  []*place // new thread-locals
	fixed   []*place
	runs    []*run
	first   []call   // run right before main
	was, is [][]hook // of the units
	lowest  map[string]uint64
}

// Whole links the latest objects of the whole program into an executable that
// was started but hasn't begun. No object of the program exists yet, so any
// change can go in, with the result that a new build would have: what didn't
// change stays where it is, functions that did are redirected, variables get
// their new initial values, and what doesn't fit in its old place moves,
// together with everything that refers to it.
func (p *Program) Whole(units []Unit, held *Held) (*Patch, error) {
	return roomy(func() (*Patch, error) { return p.link(units, held) })
}

func (p *Program) link(units []Unit, held *Held) (*Patch, error) {
	w := &whole{
		linker: p.linker(),
		held:   held, units: units, latest: map[string][]def{}, built: map[string][]def{}, defs: map[string]def{},
		items: map[*obj.Atom]*item{}, inner: map[*obj.Atom][]*obj.Sym{}, at: map[uint64][]*item{}, alien: map[uint64]bool{},
		entries: map[int][]*item{}, starts: map[int]bool{}, lowest: map[string]uint64{},
	}
	w.whole = w
	p.tlsRoom = held.Threads
	w.collect()
	w.connect()
	w.compare()
	w.spread()
	if len(w.reasons) == 0 {
		w.startup()
		w.require()
		if err := w.strays(); err != nil {
			return nil, err
		}
		if err := w.untouched(); err != nil {
			return nil, err
		}
	}
	if len(w.reasons) > 0 {
		slices.Sort(w.reasons)
		return nil, &Restart{Reasons: w.reasons}
	}
	if !w.threads() {
		return nil, &Restart{Reasons: []string{"there isn't enough room for new thread-local variables"}}
	}
	for _, step := range []func() error{w.layout, w.relocate} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	for _, pl := range slices.Concat(w.fixed, w.locals) {
		at := pl.addr
		if pl.atom.Kind == obj.TLS {
			at += w.held.Threads.Image - w.held.Threads.Offset
		}
		for _, r := range pl.atom.Relocs {
			if err := w.linker.place(pl, r, at); err != nil {
				return nil, err
			}
		}
	}
	t := w.held.Threads
	for _, wr := range w.patch.Writes {
		if at := wr.Addr - t.Image; at < t.Size {
			w.patch.Writes = append(w.patch.Writes, Write{t.Here + at, wr.Data})
		}
	}
	w.redirect()
	if err := w.room(); err != nil {
		return nil, err
	}
	w.patch.Loaded = w.loaded()
	w.publish()
	p.Code, p.DataAt = w.patch.CodeAddr+uint64(len(w.patch.Code)), w.patch.DataAddr+uint64(len(w.patch.Data))
	return w.patch, nil
}

// collect finds the definitions, and decides which of several a linker takes.
func (w *whole) collect() {
	seen := map[string]bool{}
	for i, u := range w.units {
		if seen[u.Source] {
			w.reason("%s is in the program twice", u.Source)
		}
		seen[u.Source] = true
		for _, v := range []struct {
			f  *obj.File
			to map[string][]def
		}{{u.Built, w.built}, {u.Latest, w.latest}} {
			for n, s := range v.f.Defs {
				if s.Atom == nil {
					continue
				}
				if s.Off != 0 {
					w.inner[s.Atom] = append(w.inner[s.Atom], s)
				}
				if s.Global {
					v.to[n] = append(v.to[n], def{i, s})
				}
			}
		}
	}
	for _, in := range w.inner {
		slices.SortFunc(in, func(a, b *obj.Sym) int { return cmp.Or(cmp.Compare(a.Off, b.Off), cmp.Compare(a.Name, b.Name)) })
	}
	unsure := map[*obj.Sym]bool{}
	for n, all := range w.latest {
		d, sure := w.pick(n, all)
		w.defs[n] = d
		unsure[d.sym] = !sure
	}
	for i, u := range w.units {
		for _, a := range u.Latest.Atoms {
			if w.private(a) {
				continue
			}
			it := &item{a: a, unit: i, odd: a.Name() == "" || a.Kind == obj.Text && len(w.inner[a]) > 0}
			if b := u.Built.Defs[a.Name()]; b != nil && b.Atom != nil && sameThunks(u.Built, b.Atom, u.Latest, a) {
				it.odd = false
			}
			names := a.Names
			if len(names) == 0 {
				names = w.inner[a]
			}
			for _, n := range names {
				if !n.Global || w.defs[n.Name].sym == n {
					it.names = append(it.names, n)
					it.unsure = it.unsure || unsure[n]
					it.ran = it.ran || n.Picks
				}
			}
			if len(it.names) > 0 {
				w.items[a] = it
			}
		}
	}
}

// pick returns the definition that a linker takes, and whether that is sure.
func (w *whole) pick(name string, all []def) (def, bool) {
	rank := func(d def) int {
		switch {
		case d.sym.Weak:
			return 0
		case d.sym.Atom.Section == obj.Tentative:
			return 1
		}
		return 2
	}
	best := slices.MaxFunc(all, func(a, b def) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.unit, a.unit))
	})
	var same []def
	for _, d := range all {
		if rank(d) == rank(best) {
			same = append(same, d)
		}
	}
	switch rank(best) {
	case 2:
		if len(same) > 1 {
			w.reason("%s is defined in %s and in %s", name, w.units[same[0].unit].Source, w.units[same[1].unit].Source)
		}
		return best, true
	case 1:
		return slices.MaxFunc(same, func(a, b def) int { return cmp.Compare(a.sym.Atom.Size, b.sym.Atom.Size) }), true
	}
	if !slices.ContainsFunc(same, func(d def) bool { return w.print(d, w.latestOf) != w.print(best, w.latestOf) }) {
		return best, true
	}
	sure := true
	for _, d := range same {
		if d.unit != best.unit {
			first, known := w.before(d.unit, best.unit)
			sure = sure && known
			if first {
				best = d
			}
		}
	}
	return best, sure
}

func (w *whole) latestOf(u int) *obj.File { return w.units[u].Latest }
func (w *whole) builtOf(u int) *obj.File  { return w.units[u].Built }

// print is a fingerprint that a new size changes too.
func (w *whole) print(d def, of func(int) *obj.File) string {
	return fmt.Sprint(of(d.unit).Fingerprint(d.sym.Atom), " ", d.sym.Atom.Size, " ", d.sym.Off)
}

// private reports whether an atom has no name that means anything outside its
// file or to another compile of it. Whatever refers to it has its own copy.
func (w *whole) private(a *obj.Atom) bool {
	n := a.Name()
	return a.Kind == obj.Init || obj.IsStartup(n) || strings.HasPrefix(strings.TrimLeft(n, "_"), "GCC_except_table") || n == "" && len(w.inner[a]) == 0
}

// before reports whether a linker got one unit before another. It shows in
// the addresses of what they have in the same section.
func (w *whole) before(u, v int) (is, known bool) {
	for _, sections := range [][]string{{".text", "__text"}, {".data", "__data"}, {".bss", "__bss", "__common"}} {
		a, b := w.place(u, sections), w.place(v, sections)
		if a != 0 && b != 0 {
			return a < b, true
		}
	}
	return false, false
}

func (w *whole) place(u int, sections []string) (low uint64) {
	key := fmt.Sprint(u, sections[0])
	if a, ok := w.lowest[key]; ok {
		return a
	}
	defer func() { w.lowest[key] = low }()
	f, src := w.units[u].Built, w.units[u].Source
	for _, a := range f.Atoms {
		if a.Name() == "" || a.Names[0].Weak || obj.IsStartup(a.Name()) || !slices.ContainsFunc(sections, func(s string) bool {
			rest, ok := strings.CutPrefix(a.Section, s)
			// Compilers put some functions in sections that linkers sort apart.
			return ok && (rest == "" || rest[0] == '.' && !slices.ContainsFunc([]string{".startup", ".unlikely", ".exit", ".hot", ".rel"}, func(p string) bool { return strings.HasPrefix(rest, p) }))
		}) {
			continue
		}
		if k := w.find(src, a); k != nil && (low == 0 || k.Addr < low) {
			low = k.Addr
		}
	}
	return low
}

// target returns what a reference in a file means: an item, or an atom of the
// same file that is private, or neither if the objects don't define it.
func (w *whole) target(s *obj.Sym) (it *item, private *obj.Atom, off uint64) {
	if a := s.Atom; a != nil {
		if w.private(a) {
			return nil, a, s.Off
		}
		if s.Name == "" || !s.Global {
			if it := w.items[a]; it != nil {
				return it, nil, s.Off
			}
			n := append(slices.Clone(a.Names), w.inner[a]...)[0] // another file's copy counts
			return w.items[w.defs[n.Name].sym.Atom], nil, s.Off
		}
	}
	if d, ok := w.defs[s.Name]; ok {
		return w.items[d.sym.Atom], nil, d.sym.Off
	}
	return nil, nil, 0
}

// each calls f for every reference of an atom, through the private ones it
// uses.
func (w *whole) each(file *obj.File, a *obj.Atom, f func(*obj.Sym)) {
	seen := map[*obj.Atom]bool{}
	var walk func(a *obj.Atom)
	walk = func(a *obj.Atom) {
		if seen[a] {
			return
		}
		seen[a] = true
		follow := func(rs []obj.Reloc) {
			for _, r := range rs {
				for _, s := range []*obj.Sym{r.Sym, r.Sub} {
					if s == nil {
						continue
					}
					if _, p, _ := w.target(s); p != nil {
						walk(p)
					} else {
						f(s)
					}
				}
			}
		}
		follow(a.Relocs)
		for _, r := range file.Frames[a] {
			follow(r.CIE.Relocs)
			follow(r.FDE.Relocs)
		}
	}
	walk(a)
}

// connect finds the items in the executable, and who refers to whom.
func (w *whole) connect() {
	w.hooked()
	for i := range w.units {
		for _, h := range w.is[i] {
			it := w.items[h.atom]
			if h.unnamed() && h.atom != nil && it == nil {
				it = &item{a: h.atom, unit: i, names: h.atom.Names, entry: true, end: !h.starts()}
				w.items[h.atom] = it
				w.entries[i] = append(w.entries[i], it)
			}
			if it != nil && strings.HasPrefix(h.section, ".preinit_array") {
				it.ran = true
			}
		}
	}
	for n, k := range w.Globals {
		if k.Size != 0 && len(w.built[n]) == 0 {
			w.alien[k.Addr] = true
		}
	}
	for _, it := range w.items {
		u := w.units[it.unit]
		for _, n := range it.names {
			if it.entry || n.Off != 0 {
				break
			}
			k := w.table(u.Source, n.Global)[n.Name]
			if k != nil && !slices.ContainsFunc(it.homes, func(h *Known) bool { return h.Addr == k.Addr }) {
				it.homes = append(it.homes, k)
				w.at[k.Addr] = append(w.at[k.Addr], it)
			}
		}
		seen := map[*item]bool{it: true}
		w.each(u.Latest, it.a, func(s *obj.Sym) {
			if t, _, _ := w.target(s); t != nil && !seen[t] {
				seen[t] = true
				it.uses = append(it.uses, t)
				t.users = append(t.users, it)
			}
		})
	}
}

// compare starts with everything that differs from the executable.
func (w *whole) compare() {
	for i, u := range w.units {
		was, is := w.was[i], w.is[i]
		if !slices.EqualFunc(was, is, func(a, b hook) bool { return a.same(u.Built, b, u.Latest) }) {
			w.starts[i] = true
			for _, it := range w.entries[i] {
				w.stale(it)
			}
			if m := w.main(); m != nil && !slices.ContainsFunc(was, hook.starts) {
				w.stale(m) // what is first may have to run right before it
			}
		}
		w.checkCollected(u.Source, u.Built, u.Latest)
		w.checkStack(u.Built, u.Latest)
	}
	for _, it := range w.items {
		if it.entry {
			continue
		}
		u := w.units[it.unit]
		for _, n := range it.names {
			if !n.Global {
				b := u.Built.Defs[n.Name]
				if b == nil || b.Atom == nil || b.Global {
					w.stale(it)
				} else if it.was = b.Atom; w.print(def{it.unit, b}, w.builtOf) != w.print(def{it.unit, n}, w.latestOf) {
					w.stale(it)
				}
				continue
			}
			all := w.built[n.Name]
			if len(all) == 0 {
				w.add(it, n)
				continue
			}
			it.was = all[0].sym.Atom
			if w.changed(n.Name) {
				w.stale(it)
			}
		}
		if it.a.Kind != obj.Text && it.was != nil && it.was.Align < it.a.Align && slices.ContainsFunc(it.homes, func(k *Known) bool { return k.Addr%it.a.Align != 0 }) {
			w.stale(it)
		}
	}
}

// changed reports whether a global name stands for something else than in the
// executable.
func (w *whole) changed(name string) bool {
	was, is := w.built[name], w.latest[name]
	if slices.EqualFunc(was, is, func(a, b def) bool { return a.unit == b.unit && w.print(a, w.builtOf) == w.print(b, w.latestOf) }) {
		return false
	}
	now := w.print(w.defs[name], w.latestOf)
	return slices.ContainsFunc(was, func(d def) bool { return w.print(d, w.builtOf) != now })
}

// add handles a global name that the program's files didn't have.
func (w *whole) add(it *item, n *obj.Sym) {
	constant := it.a.Kind == obj.Text || it.a.Kind == obj.ROData
	if w.Globals[n.Name] != nil {
		// A library in the executable has it, too.
		if !n.Weak || !constant {
			w.reason("%s is also in another part of the program", n.Name)
		}
		return
	}
	if !n.Weak || !constant {
		// Libraries that use the name would use this one in a new build.
		if v, err := w.Lookup(n.Name); err != nil || v != 0 {
			w.reason("%s is also in a library", n.Name)
		}
	}
	if w.held.Imports[n.Name] && !w.refers(n.Name) {
		w.reason("%s is new, and another part of the program uses the name", n.Name)
	}
	if !n.Weak && w.plugins() {
		w.reason("%s is new, and the program can look up names in itself", n.Name)
	}
	w.stale(it)
}

// refers reports whether a source of the program used a name that none of
// them defined.
func (w *whole) refers(name string) bool {
	return slices.ContainsFunc(w.units, func(u Unit) bool {
		return slices.ContainsFunc(u.Built.Atoms, func(a *obj.Atom) bool {
			return slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Sym.Atom == nil && r.Sym.Name == name })
		})
	})
}

// plugins reports whether the program exports its functions, for plugins or
// for itself to find by name.
func (w *whole) plugins() bool {
	return (w.held.Exports["main"] || w.held.Exports["_main"]) && w.byName()
}

func (w *whole) byName() bool {
	return slices.ContainsFunc([]string{"dlsym", "dlvsym", "dlopen", "_dlsym", "_dlopen"}, func(n string) bool { return w.held.Imports[n] })
}

// stale says that the executable's copy of an item won't do.
func (w *whole) stale(it *item) {
	switch {
	case it.state != kept:
		return
	case w.Foreign[w.units[it.unit].Source] != "":
		w.reason("%s", w.Foreign[w.units[it.unit].Source])
	case it.end:
		w.reason("the code that runs at the end changed in %s", w.units[it.unit].Source)
	case it.odd:
		w.reason("the section %s has several functions, and one of them changed", it.a.Section)
	case it.unsure:
		w.reason("files have different versions of %s, and it isn't clear which one the linker takes", it.names[0].Name)
	case it.entry:
		it.state = stays
		w.starts[it.unit] = true
	case w.fits(it):
		it.state = stays
	default:
		it.state = placed
		if it.a.Kind == obj.TLS && w.held.Threads.Size == 0 {
			w.reason("new thread-local variable: %s", strings.TrimSuffix(it.names[0].Name, tlvInit))
		} else if it.a.Kind == obj.TLS && it.a.Align > 64 {
			w.reason("the alignment of the new thread-local %s is too large", it.names[0].Name)
		}
		if custom(w.units[it.unit].Latest, it.a.Section) {
			w.reason("%s can't stay in its section", it.names[0].Name)
		}
		for _, n := range it.names {
			if err := w.wrapped(n.Name); err != nil {
				w.reason("%v", err)
			}
		}
	}
	w.queue = append(w.queue, it)
}

// fits reports whether the item can go where the executable has it: a jump to
// a function, or the content of a variable.
func (w *whole) fits(it *item) bool {
	for _, k := range it.homes {
		if len(w.at[k.Addr]) > 1 || w.alien[k.Addr] {
			return false // it isn't the only one there
		}
		if it.a.Kind == obj.Text && w.Entry(w.units[it.unit].Source, k, it.names[0].Name) != "" {
			return false
		}
	}
	if it.a.Kind == obj.Text {
		return len(it.homes) > 0
	}
	if len(it.homes) != 1 || it.was == nil || it.a.Kind == obj.TLS {
		return false
	}
	writable := func(a *obj.Atom) bool { return a.Kind == obj.Data || a.Kind == obj.BSS }
	k := it.homes[0]
	return k.Size >= it.a.Size && k.Addr%max(it.a.Align, 1) == 0 && it.was.EntSize == 0 && it.a.EntSize == 0 &&
		it.was.Kind != obj.Text && it.was.Kind != obj.TLS && (writable(it.was) || !writable(it.a)) &&
		slices.EqualFunc(w.inner[it.was], w.inner[it.a], func(a, b *obj.Sym) bool { return a.Name == b.Name && a.Off == b.Off })
}

// spread follows what a change means for the rest: whatever refers to
// something that moved has to change too.
func (w *whole) spread() {
	inlined := map[int]bool{}
	for len(w.queue) > 0 {
		it := w.queue[len(w.queue)-1]
		w.queue = w.queue[:len(w.queue)-1]
		for _, t := range it.uses {
			if len(t.homes) == 0 && !t.entry {
				w.stale(t)
			}
		}
		for _, u := range it.users {
			if it.state == placed || labels(u.a, it.a) {
				w.stale(u)
			}
		}
		if w.units[it.unit].Inlined && !inlined[it.unit] {
			inlined[it.unit] = true
			for _, o := range w.items {
				if o.unit == it.unit && o.a.Kind == obj.Text {
					w.stale(o)
				}
			}
		}
	}
	for _, it := range w.items {
		if it.ran && w.uses(it, map[*item]bool{}) {
			w.reason("%s ran before the changes were there (ifunc, target_clones or .preinit_array)", it.names[0].Name)
		}
	}
}

// uses reports whether an item changed, or something that it needs.
func (w *whole) uses(it *item, seen map[*item]bool) bool {
	seen[it] = true
	return it.state != kept || slices.ContainsFunc(it.uses, func(t *item) bool { return !seen[t] && w.uses(t, seen) })
}

// require loads what the new program needs.
func (w *whole) require() {
	for _, it := range w.items {
		switch {
		case it.state != stays || it.entry:
		case it.a.Kind == obj.Text:
			w.load(w.units[it.unit].Latest, w.units[it.unit].Source, it.a)
		default:
			b := make([]byte, it.homes[0].Size)
			copy(b, it.a.Data)
			w.patch.Writes = append(w.patch.Writes, Write{it.homes[0].Addr, b})
			w.fixed = append(w.fixed, &place{file: w.units[it.unit].Latest, source: w.units[it.unit].Source, atom: it.a, addr: it.homes[0].Addr})
		}
	}
	slices.SortFunc(w.order, func(a, b *place) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.atom.Index, b.atom.Index))
	})
	for _, pl := range w.fixed {
		for _, r := range pl.atom.Relocs {
			w.visit(pl, r, false)
		}
	}
	for _, u := range w.units {
		for _, n := range u.Keep {
			if it := w.items[u.Latest.Defs[n].Atom]; it != nil && it.state == placed {
				w.load(u.Latest, u.Source, it.a)
			}
		}
	}
	w.follow()

	// A linker also wants what nothing uses yet.
	for _, it := range w.items {
		if it.state == kept {
			continue
		}
		u := w.units[it.unit]
		w.each(u.Latest, it.a, func(s *obj.Sym) {
			if t, _, _ := w.target(s); t == nil {
				w.visit(&place{file: u.Latest, source: u.Source, atom: it.a}, obj.Reloc{Sym: s}, false)
			}
		})
	}
	for _, u := range w.units {
		for _, a := range u.Latest.Atoms {
			for _, r := range a.Relocs {
				if r.Sym.Atom == nil && len(w.built[r.Sym.Name]) > 0 && len(w.latest[r.Sym.Name]) == 0 {
					w.reason("%s is gone, but %s still uses it", r.Sym.Name, u.Source)
				}
			}
		}
	}
}

// threads finds room for the thread-locals that were loaded. It reports false
// if there isn't enough.
func (w *whole) threads() bool {
	t := w.held.Threads
	at := t.Offset
	w.order = slices.DeleteFunc(w.order, func(pl *place) bool {
		if pl.atom.Kind != obj.TLS {
			return false
		}
		pl.addr = align(at, pl.atom.Align)
		at = pl.addr + pl.atom.Size
		b := make([]byte, pl.atom.Size)
		copy(b, pl.atom.Data)
		w.locals = append(w.locals, pl)
		w.patch.Writes = append(w.patch.Writes, Write{pl.addr - t.Offset + t.Image, b})
		return true
	})
	slices.SortFunc(w.patch.Writes, func(a, b Write) int { return cmp.Compare(a.Addr, b.Addr) })
	return at-t.Offset <= t.Size
}

// resolve returns the address a reference from pl to s stands for in the new
// program.
func (w *whole) resolve(pl *place, s *obj.Sym, r obj.Reloc, unwind bool) (uint64, error) {
	if unwind && s.Atom == pl.atom {
		return pl.addr + s.Off, nil
	}
	if s.Atom == nil {
		if err := w.wrapped(s.Name); err != nil {
			return 0, err
		}
	}
	it, private, off := w.target(s)
	switch {
	case private != nil:
		return w.load(pl.file, pl.source, private).addr + off, nil
	case it != nil && slices.ContainsFunc(it.names, func(n *obj.Sym) bool { return n.Picks }):
		return 0, picked(s.Name)
	case it == nil:
		return w.extern(s, r.ThreadLocal)
	case it.state == placed || len(it.homes) == 0:
		return w.load(w.units[it.unit].Latest, w.units[it.unit].Source, it.a).addr + off, nil
	}
	if it.a.Kind == obj.Text {
		if c := w.placed[it.a]; c != nil && !s.Thunk() && pl.file.At(pl.atom, r, &obj.Sym{Off: off}) != 0 {
			return c.addr + off, nil
		}
	}
	if k := w.table(w.units[it.unit].Source, s.Global)[s.Name]; k != nil && s.Name != "" && (off == 0 || s.Thunk()) {
		return k.Addr, nil
	}
	return it.homes[0].Addr + off, nil
}

// untouched makes sure that the variables that change still have the content
// they were linked with. A library may have called the program already: its
// own malloc, for example.
func (w *whole) untouched() error {
	for _, it := range w.items {
		if it.state == kept || it.entry || it.a.Kind == obj.Text || it.a.Kind == obj.TLS || it.was == nil || it.was.Kind == obj.TLS {
			continue
		}
		for _, k := range it.homes {
			n := it.was.Size
			if w.held.Exact && k.Size != 0 && k.Size != n {
				w.reason("%s isn't what its source says", it.names[0].Name)
				continue
			}
			if k.Size != 0 {
				n = min(n, k.Size)
			}
			b, err := w.held.Read(k.Addr, n)
			if err != nil {
				return err
			}
			want := make([]byte, n)
			copy(want, it.was.Data)
			for _, r := range it.was.Relocs {
				size := uint64(4)
				if r.Kind.Wide() {
					size = 8
				}
				if r.Off < n {
					copy(want[r.Off:min(r.Off+size, n)], b[r.Off:])
				}
			}
			if string(want) != string(b) {
				w.reason("%s was in use before the program began", it.names[0].Name)
			}
		}
	}
	return nil
}

// publish describes the program as it is now, for the next patches.
func (w *whole) publish() {
	for _, u := range w.units {
		for n, s := range u.Built.Defs {
			if s.Atom == nil {
				continue
			}
			t := w.table(u.Source, s.Global)
			switch d := u.Latest.Defs[n]; {
			case s.Global && len(w.latest[n]) == 0, !s.Global && (d == nil || d.Global):
				delete(t, n)
			}
		}
		w.taken[u.Source] = u.Latest.Pointed()
		w.absent[u.Source], w.ran[u.Source] = map[string]bool{}, runs(u.Latest)
		w.Objects[u.Source] = u.Latest
	}
	for _, it := range w.items {
		u := w.units[it.unit]
		fp := u.Latest.Fingerprint(it.a)
		pl := w.placed[it.a]
		if pl != nil && it.a.Kind == obj.Text {
			w.remember(pl)
		}
		if it.state == placed {
			for _, n := range w.inner[it.a] {
				delete(w.table(u.Source, n.Global), n.Name)
				if pl != nil {
					w.table(u.Source, n.Global)[n.Name] = &Known{Addr: pl.addr + n.Off, FP: fp, Kind: it.a.Kind, TLS: it.a.Kind == obj.TLS}
				}
			}
		}
		for _, n := range it.names {
			if it.entry || n.Off != 0 {
				continue
			}
			t := w.table(u.Source, n.Global)
			switch {
			case it.state == placed && pl != nil:
				t[n.Name] = &Known{Addr: pl.addr, Size: it.a.Size, FP: fp, Kind: it.a.Kind, TLS: it.a.Kind == obj.TLS, Added: n.Global && !n.Hidden && len(w.built[n.Name]) == 0}
			case it.state == placed:
				delete(t, n.Name) // nothing uses it yet
			case t[n.Name] != nil:
				t[n.Name].FP = fp
				if it.a.Kind == obj.Text && pl != nil {
					t[n.Name].jumps, t[n.Name].spans = true, w.spans(pl)
				}
			case len(it.homes) > 0:
				k := *it.homes[0]
				k.FP = fp
				t[n.Name] = &k
			default:
				w.absent[u.Source][n.Name] = true
			}
		}
	}
}
