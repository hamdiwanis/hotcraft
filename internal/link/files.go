package link

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Move says that a function, or a variable it uses, is in another file now.
type Move struct{ From, To string }

// Rival is a function or variable of a file that isn't part of the program. If
// it were, the program would use this one.
type Rival struct{ Name, Source string }

// Double is a variable that a file has a new one of now, while the other file still has
// the one that it used.
type Double struct{ Name, Source, Other string }

type transfer struct {
	k            *Known
	from, source string
	atom         *obj.Atom
}

type symbol struct{ source, name string } // source is empty for a global one

// Shelve sets a file aside if the program has nothing of it. The program can
// still load it when something needs it.
func (p *Program) Shelve(source string) bool {
	strong := false
	f := p.Objects[source]
	for _, a := range f.Atoms {
		for _, n := range a.Names {
			if n.Global && !n.Weak {
				strong = true
			}
			if p.table(source, n.Global)[n.Name] != nil && !(n.Weak && p.elsewhere(source, n.Name)) {
				return false
			}
		}
	}
	if !strong {
		return false // all it has is what other files may have too
	}
	p.Shelf(source, f)
	delete(p.Objects, source)
	delete(p.absent, source)
	delete(p.ran, source)
	delete(p.taken, source)
	return true
}

// Shelf adds a file that the program has nothing of.
func (p *Program) Shelf(source string, f *obj.File) { p.Spare = with(p.Spare, source, f) }

func (p *Program) elsewhere(source, name string) bool {
	for src, f := range p.Objects {
		if src != source && defines(f, name) {
			return true
		}
	}
	return false
}

func with[K comparable, V any](m map[K]V, k K, v V) map[K]V {
	if m == nil {
		m = map[K]V{}
	}
	m[k] = v
	return m
}

func defines(f *obj.File, name string) bool {
	return f != nil && f.Defs[name] != nil && f.Defs[name].Atom != nil
}

func strong(f *obj.File, name string) bool {
	return defines(f, name) && f.Defs[name].Global && !f.Defs[name].Weak
}

func tentative(s *obj.Sym) bool { return s.Atom != nil && s.Atom.Section == obj.Tentative }

// largest returns the one of the variables without an initial value that the
// linker makes the program's.
func (l *linker) largest(source string, a *obj.Atom) (string, *obj.Atom) {
	for _, src := range slices.Sorted(maps.Keys(l.objects)) {
		if d := l.objects[src].Defs[a.Name()]; d != nil && tentative(d) && d.Atom.Size > a.Size {
			source, a = src, d.Atom
		}
	}
	return source, a
}

func (l *linker) file(source string) *obj.File {
	if f := l.objects[source]; f != nil {
		return f
	}
	return l.shelf[source]
}

// arrange sorts this save's files into those that the program has, those that
// it has nothing of, and those that are gone.
func (l *linker) arrange() {
	l.objects, l.shelf = maps.Clone(l.Objects), maps.Clone(l.Spare)
	if l.shelf == nil {
		l.shelf = map[string]*obj.File{}
	}
	var out []Change
	for _, c := range l.changes {
		switch {
		case l.objects[c.Source] == nil:
			l.shelf[c.Source] = c.New
			if l.keep = with(l.keep, c.Source, c); c.New == nil {
				delete(l.shelf, c.Source)
			}
			continue
		case c.New == nil:
			delete(l.objects, c.Source)
			c.New = &obj.File{}
		default:
			l.objects[c.Source] = c.New
		}
		out = append(out, c)
	}
	l.changes = out
	for n, src := range l.loose {
		if l.file(src) == nil {
			delete(l.Globals, n)
			delete(l.loose, n)
		}
	}
	l.Program.Next = l.objects
}

// Latest returns the objects with the changes that are being linked, if any are.
func (p *Program) Latest() map[string]*obj.File {
	if p.Next != nil {
		return p.Next
	}
	return p.Objects
}

// Has reports whether a file has a function or variable that others can use
// instead of their own. It may not be in the program: nothing uses it yet.
func (p *Program) Has(name string) bool {
	for _, f := range p.Latest() {
		if Shown(f, name) {
			return true
		}
	}
	return false
}

func Shown(f *obj.File, name string) bool {
	d := f.Defs[name]
	return d != nil && d.Atom != nil && d.Global && !d.Hidden && !d.Weak
}

// clash returns a function or variable that a spare file has and the program
// too, from a file that still has it. Such a file isn't part of the program:
// it couldn't be linked.
func (l *linker) clash(source string) string {
	f := l.shelf[source]
	for _, n := range slices.Sorted(maps.Keys(f.Defs)) {
		if k := l.Globals[n]; k == nil || !strong(f, n) {
			continue
		} else if k.FP == "" {
			return n
		}
		for src, o := range l.objects {
			if src != source && strong(o, n) {
				return n
			}
		}
	}
	return ""
}

// homes returns the files that define a function or variable the program lacks,
// or that its file lost. A file that the program has comes first; then only
// new ones if fresh is set.
func (l *linker) homes(name string, fresh bool) []string {
	var weak []string
	for _, files := range []map[string]*obj.File{l.objects, l.shelf} {
		var out []string
		for _, src := range slices.Sorted(maps.Keys(files)) {
			f := files[src]
			if !defines(f, name) || !f.Defs[name].Global {
				continue
			}
			if l.shelf[src] != nil && (fresh && !l.fresh(src) || l.clash(src) != "") {
				continue
			}
			if f.Defs[name].Weak {
				weak = append(weak, src)
			} else {
				out = append(out, src)
			}
		}
		if set := slices.DeleteFunc(slices.Clone(out), func(src string) bool { return tentative(files[src].Defs[name]) }); len(set) > 0 {
			return set
		} else if len(out) > 0 {
			return out[:1]
		}
	}
	return weak[:min(1, len(weak))]
}

func (l *linker) fresh(source string) bool {
	return l.Fresh[source] || l.Spare[source] == nil && !l.keep[source].Old
}

// found is what defines a symbol that the program doesn't have: one of its
// files, or a library, which has it at addr.
type found struct {
	file string
	addr uint64
	err  error
}

func (l *linker) source(name string, threadLocal bool) found {
	if f, ok := l.found[name]; ok {
		return f
	}
	src := l.homes(name, false)
	var f found
	if len(src) == 0 || l.shelf[src[0]] != nil {
		var none error
		var own bool
		if threadLocal {
			var module, at uint64
			if module, at, none = l.Thread(name); none == nil && module == l.TLSModule { // it may be in several libraries, or in none
				own = l.wasOwn(name, l.TLSBase+at)
			}
		}
		if none == nil {
			if f.addr, f.err = l.lookup(name); own || l.wasOwn(name, f.addr) || len(src) > 0 && l.constant(name, f.addr) {
				f.addr = 0
			}
		} else if len(src) == 0 {
			l.lacks(name)
			f.err = none
		}
	}
	switch {
	case f.err != nil:
	case len(src) == 0 || f.addr != 0 && !slices.ContainsFunc(src, l.fresh):
		if f.addr != 0 {
			l.patch.Libs = append(l.patch.Libs, name)
		}
	case f.addr != 0:
		f.err = fmt.Errorf("%s is in %s, and in a library too", name, tell(src))
	case len(src) > 1:
		l.twice = true
		f.err = fmt.Errorf("%s is in %s, and only one of them can be part of the program", name, tell(src))
	default:
		f.file = src[0]
	}
	l.found[name] = f
	return f
}

// wasOwn reports whether the loader found a variable of the program that has another name
// now, or is static.
func (l *linker) wasOwn(name string, addr uint64) bool {
	if l.outlived[name] && l.Globals[name].Addr == addr {
		return true
	}
	for g, k := range l.past.went {
		if addr != 0 && g.Name == name && k.Addr == addr {
			return true
		}
	}
	return false
}

// constant reports whether the loader found the program's own old text of a constant.
func (l *linker) constant(name string, addr uint64) bool {
	k := l.Globals[name]
	return k != nil && k.Kind == obj.ROData && k.FP != "" && k.Addr == addr
}

// defined finds what a file of the program defines.
func (l *linker) defined(name string) (*obj.File, string, *obj.Sym) {
	var weak string
	for _, src := range slices.Concat(slices.Sorted(maps.Keys(l.objects)), l.patch.Joined) {
		if f := l.file(src); strong(f, name) {
			return f, src, f.Defs[name]
		} else if weak == "" && has(f, name, true) {
			weak = src
		}
	}
	if weak == "" {
		return nil, "", nil
	}
	return l.file(weak), weak, l.file(weak).Defs[name]
}

// nowhere is the error for a symbol that nothing defines.
func (l *linker) nowhere(name string) error {
	l.lacks(name)
	return errors.Join(fmt.Errorf("the program has no %s, nor do its libraries", name), l.unfit(name))
}

// unfit says why a new file that has a symbol, or may have it, isn't taken.
func (l *linker) unfit(name string) error {
	for _, src := range slices.Sorted(maps.Keys(l.shelf)) {
		if strong(l.shelf[src], name) {
			if also := l.clash(src); also != "" {
				return fmt.Errorf("%s defines it, but also %s like the program, so it can't be part of it", filepath.Base(src), also)
			}
		}
	}
	if l.Library {
		return errors.New("if it is in a new file: hotcraft can't add one to a library, only a build can")
	}
	return nil
}

func (l *linker) lacks(name string) {
	if !slices.Contains(l.missing, name) {
		l.missing = append(l.missing, name)
	}
}

// Refers reports whether a file of the program uses a symbol from elsewhere.
func (p *Program) Refers(name string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(p.Objects)), func(f *obj.File) bool { return refers(f, name) })
}

// Homeless reports whether no file had a function of the program after the last save.
func (p *Program) Homeless(name string) bool { return p.homeless[name] != "" }

func refers(f *obj.File, name string) bool {
	return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
		return slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Sym != nil && r.Sym.Atom == nil && r.Sym.Name == name })
	})
}

// rest notes what has no part in the patch.
func (l *linker) rest() {
	l.doubles()
	for _, a := range l.idle {
		if l.placed[a] == nil {
			l.patch.Idle = append(l.patch.Idle, a.Name())
		}
	}
	for _, src := range slices.Sorted(maps.Keys(l.keep)) {
		c := l.keep[src]
		if c.New == nil || c.taker || !l.fresh(c.Source) || slices.Contains(l.patch.Joined, c.Source) || l.clash(c.Source) != "" {
			continue
		}
		weak, library := l.without(l.unknown(&obj.File{}, c.New), c.New)
		names := append(weak, library...)
		for n := range c.New.Defs {
			if strong(c.New, n) && l.Globals[n] != nil && l.elsewhere(c.Source, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		for _, n := range names {
			l.patch.Rivals = append(l.patch.Rivals, Rival{n, c.Source})
		}
	}
}

// tell names files.
func tell(sources []string) string {
	var names []string
	for _, s := range sources {
		names = append(names, filepath.Base(s))
	}
	return strings.Join(names, " and ")
}

// orphaned refuses code that begins to use a variable that only the program still has. No
// build could link it, or another variable is to come in its place.
func (l *linker) orphaned() {
	names := maps.Clone(l.orphans)
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		if old == nil {
			continue
		}
		for n, d := range old.Defs {
			if strong(old, n) && isVariable(d.Atom) && l.Globals[n] != nil && !defines(c.New, n) {
				names = with(names, n, true)
			}
		}
	}
	if len(names) == 0 {
		return
	}
	homeless := func() {
		for _, src := range l.members() {
			maps.DeleteFunc(names, func(n string, _ bool) bool { return has(l.file(src), n, true) })
		}
	}
	homeless()
	for _, n := range slices.Sorted(maps.Keys(names)) {
		var users []string
		for _, c := range l.changes {
			if old := l.Objects[c.Source]; c.New != nil && refers(c.New, n) && (old == nil || !refers(old, n) && !defines(old, n)) {
				users = append(users, c.Source)
			}
		}
		if len(users) == 0 {
			continue
		}
		switch to := l.homes(n, false); len(to) {
		case 0:
			more := l.unfit(n)
			if !l.Library {
				l.lacks(n)
			}
			for _, src := range users {
				l.reason("%s uses the variable %s, and no file of the program has that anymore", filepath.Base(src), n)
			}
			if more != nil {
				l.reason("%s", more)
			}
		case 1:
			l.join(to[0])
		default:
			l.twice = true
			l.reason("%s is in %s now, and only one of them can be part of the program", n, tell(to))
		}
	}
	l.patch.commit = append(l.patch.commit, func() {
		homeless()
		l.orphans = names
	})
}

// moves finds functions that went to another file. They keep their address, and
// the static variables they use keep their values.
func (l *linker) moves() []transfer {
	l.outlive()
	lost := map[string]string{}
	maps.Copy(lost, l.homeless)
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		for n, d := range old.Defs {
			if strong(old, n) && d.Atom.Kind == obj.Text && l.Globals[n] != nil && !defines(c.New, n) {
				lost[n] = c.Source
			}
		}
	}
	var out []transfer
	done, constants := map[*Known]bool{}, map[*obj.Atom]bool{}
	var move func(k *Known, from, to string, a *obj.Atom)
	var follow func(from, to string, a *obj.Atom)
	follow = func(from, to string, a *obj.Atom) {
		for _, r := range a.Relocs {
			for _, s := range []*obj.Sym{r.Sym, r.Sub} {
				if s == nil || s.Atom == nil || s.Atom == a || s.Atom.Kind == obj.Text && obj.IsStartup(s.Atom.Name()) {
					continue
				}
				t := s.Atom
				if !named(t) {
					if !constants[t] {
						constants[t] = true
						follow(from, to, t)
					}
					continue
				}
				if l.find(to, t) != nil {
					continue
				}
				if was := l.inherit(from, to, t); was != nil && t.Kind == obj.Text {
					move(was, from, to, t)
				} else if was != nil && t.Kind == obj.ROData {
					follow(from, to, t)
				} else if was == nil && t.Kind != obj.Text && t.Kind != obj.ROData && l.absent[from][t.Name()] && !defines(l.objects[from], t.Name()) {
					l.lost = append(l.lost, t.Name())
				}
			}
		}
	}
	move = func(k *Known, from, to string, a *obj.Atom) {
		if done[k] {
			return
		}
		done[k] = true
		if !l.movable(from, to, a.Name()) {
			return
		}
		l.checkNames(k, to, a)
		out = append(out, transfer{k, from, to, a})
		if m := (Move{from, to}); from != to && !slices.Contains(l.patch.Moves, m) {
			l.patch.Moves = append(l.patch.Moves, m)
		}
		follow(from, to, a)
	}
	for _, n := range slices.Sorted(maps.Keys(lost)) {
		from := lost[n]
		if k := l.Globals[n]; l.outlived[n] {
			l.patch.commit = append(l.patch.commit, func() {
				if delete(l.homeless, n); l.Globals[n] == k {
					delete(l.Globals, n)
				}
			})
			continue
		}
		if defines(l.objects[from], n) { // it's back
			l.patch.commit = append(l.patch.commit, func() { delete(l.homeless, n) })
			continue
		}
		switch to := l.homes(n, true); len(to) {
		case 0:
			l.patch.Lost = append(l.patch.Lost, n)
			l.patch.commit = append(l.patch.commit, func() { l.homeless = with(l.homeless, n, from) })
		case 1:
			move(l.Globals[n], from, to[0], l.file(to[0]).Defs[n].Atom)
			l.patch.commit = append(l.patch.commit, func() { delete(l.homeless, n) })
		default:
			l.twice = true
			l.reason("%s is in %s now, and only one of them can be part of the program", n, tell(to))
		}
	}
	l.values()
	for _, m := range l.patch.Moves {
		for _, a := range l.ranIn(m) {
			for _, b := range parts(a) {
				follow(m.From, m.To, b)
			}
			key := l.file(m.To).StartKey(a)
			l.patch.commit = append(l.patch.commit, func() { delete(l.ran[m.From], key) })
		}
		l.checkCount(m)
	}
	for _, t := range out {
		l.join(t.source)
	}
	for _, m := range l.patch.Moves {
		l.join(m.To)
	}
	l.adopted()
	l.orphaned()
	return out
}

// movable refuses what moves from or to an optimised file.
func (l *linker) movable(from, to, name string) bool {
	for _, src := range []string{from, to} {
		if l.plain[src] != nil {
			l.reason("%s is in %s now, and %s runs without optimisation only for now", name, filepath.Base(to), filepath.Base(src))
			return false
		} else if l.Optimised[src] {
			l.reason("%s is in %s now, and %s is optimised", name, filepath.Base(to), filepath.Base(src))
			return false
		}
	}
	return true
}

// current reports whether the code of k, which a file had before, still has what a
// refers to now. Fingerprints only have the names.
func (l *linker) current(k *Known, from, source string, a *obj.Atom) bool {
	uses := k.uses
	if old := l.Objects[from]; uses == nil && from != source && old != nil {
		for _, o := range old.Atoms {
			if l.Program.find(from, o) == k {
				uses = places(l.Program.present, from, o)
			}
		}
	}
	if uses == nil {
		return from != source || !l.unveils(source, a)
	}
	return slices.Equal(uses, places(l.present, source, a))
}

// unveils reports whether code uses a thread-local that was static before. Its fingerprint
// doesn't say so.
func (l *linker) unveils(source string, a *obj.Atom) bool {
	old := l.Objects[source]
	return old != nil && slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool {
		if r.Sym == nil || !r.Sym.Global {
			return false
		}
		was := old.Defs[r.Sym.Name]
		return was != nil && !was.Global && was.Atom != nil && was.Atom.Kind == obj.TLS
	})
}

// away notes what the code that leaves the source refers to. Until it comes back,
// the names can become those of something else.
func (l *linker) away() {
	for _, c := range l.changes {
		for _, a := range l.Objects[c.Source].Atoms {
			for _, n := range a.Names {
				k := l.table(c.Source, n.Global)[n.Name]
				stays := defines(c.New, n.Name) || n.Global && slices.ContainsFunc(slices.Collect(maps.Values(l.objects)), func(f *obj.File) bool { return has(f, n.Name, true) })
				if k == nil || k.uses != nil || stays {
					continue
				}
				uses := places(l.Program.present, c.Source, a)
				l.patch.commit = append(l.patch.commit, func() { k.uses = uses })
			}
		}
	}
	here := func(source string) {
		for n, s := range l.file(source).Defs {
			if s.Atom == nil {
				continue
			}
			for _, k := range []*Known{l.was(source, s.Atom), l.table(source, s.Global)[n]} {
				if k != nil {
					l.patch.commit = append(l.patch.commit, func() { k.uses = nil })
				}
			}
		}
	}
	for _, c := range l.changes {
		if l.objects[c.Source] != nil {
			here(c.Source)
		}
	}
	for _, src := range l.patch.Joined {
		here(src)
	}
}

// places lists where the program has what an atom refers to, also through what
// has no name.
func places(find func(source string, s *obj.Sym) *Known, source string, a *obj.Atom) []uint64 {
	out, seen := []uint64{}, map[*obj.Atom]bool{a: true}
	var list func(a *obj.Atom)
	list = func(a *obj.Atom) {
		for _, r := range a.Relocs {
			for _, s := range []*obj.Sym{r.Sym, r.Sub} {
				if s == nil || s.Atom != nil && seen[s.Atom] {
					continue
				}
				if s.Atom != nil && !named(s.Atom) {
					seen[s.Atom] = true
					list(s.Atom)
				} else if k := find(source, s); k != nil {
					out = append(out, k.Addr)
				} else {
					out = append(out, 0)
				}
			}
		}
	}
	list(a)
	return out
}

// named reports whether a fingerprint has only the name of this, not what's in it.
func named(a *obj.Atom) bool {
	n := a.Name()
	return n != "" && !obj.IsStartup(n) && !obj.IsPart(n) && (a.Kind != obj.ROData || obj.IsVTable(n) || obj.IsTypeInfo(n))
}

// ranIn returns the startup functions of a file that ran in the one that
// others came from.
func (l *linker) ranIn(m Move) (out []*obj.Atom) {
	f, ran := l.file(m.To), l.ran[m.From]
	var still map[string]bool
	if from := l.objects[m.From]; from != nil {
		still = runs(from)
	}
	fns, _ := f.Starts()
	for _, a := range fns {
		if key := f.StartKey(a); ran[key] && !still[key] && l.matchedIn(m, strings.Fields(key)[1:]) {
			out = append(out, a)
		}
	}
	return out
}

// hasRun returns the keys of what a file runs at startup and has run already,
// also in the files that its functions were in.
func (l *linker) hasRun(source string) map[string]bool {
	out := l.ran[source]
	for _, m := range l.patch.Moves {
		if m.To != source {
			continue
		}
		f := l.file(source)
		for _, a := range l.ranIn(m) {
			if !slices.ContainsFunc(setUp(f, a), func(v *obj.Atom) bool { return l.find(source, v) == nil }) {
				out = with(maps.Clone(out), f.StartKey(a), true)
			}
		}
	}
	return out
}

// matchedIn reports whether unnamed types are those of the file that they were in.
// Another type can have the number that one had there.
func (l *linker) matchedIn(m Move, ids []string) bool {
	return !slices.ContainsFunc(ids, func(id string) bool { return l.paired[m.To][id] != m.From })
}

// checkNames refuses to let two names of what moves go apart, or two others
// together: the program has both at one address.
func (l *linker) checkNames(k *Known, to string, a *obj.Atom) {
	if l.aliases == nil {
		l.aliases = map[uint64][]symbol{}
		for n, k := range l.Globals {
			l.aliases[k.Addr] = append(l.aliases[k.Addr], symbol{"", n})
		}
		for src, t := range l.Locals {
			for n, k := range t {
				l.aliases[k.Addr] = append(l.aliases[k.Addr], symbol{src, n})
			}
		}
	}
	f := l.file(to)
	apart := func(n string) { l.reason("%s stands for something else now (an alias)", n) }
	if f.Parts(a) != nil {
		l.reason("%s is in the section %s now, with others", a.Name(), a.Section)
	}
	for _, n := range a.Names {
		if o := l.Globals[n.Name]; n.Global && o != nil && o.Addr != k.Addr && !l.outlived[n.Name] {
			apart(n.Name)
		}
	}
	for _, n := range l.aliases[k.Addr] {
		for src, o := range l.objects {
			if (n.source == "" || n.source == src) && has(o, n.name, n.source == "") && o.Defs[n.name].Atom != a && !(defines(f, n.name) && f.Defs[n.name].Atom == a) {
				apart(n.name)
			}
		}
		if n.source == "" && has(f, n.name, true) && f.Defs[n.name].Atom != a {
			apart(n.name)
		}
	}
}

// checkCount is checkStatics for functions that moved.
func (l *linker) checkCount(m Move) {
	was, is := map[string]int{}, map[string]int{}
	for n := range l.Locals[m.From] {
		if s, ok := obj.Static(n); ok {
			was[s]++
		}
	}
	for _, a := range l.file(m.To).Atoms {
		if s, ok := obj.Static(a.Name()); ok && !a.Names[0].Global && a.Kind != obj.Text && a.Kind != obj.ROData {
			is[s]++
		}
	}
	for _, a := range l.file(m.To).Atoms {
		if s, ok := obj.Static(a.Name()); ok && was[s] > 0 && is[s] > 0 && was[s] != is[s] {
			l.reason("there are several static variables like %s, and one was added or removed", a.Name())
		}
	}
}

// copied reports whether a function or variable that is new in a file is in
// another one too. That can't be linked, and one of them may go with the next
// save.
func (l *linker) copied(source string, a *obj.Atom) bool {
	n := a.Names[0]
	if !n.Global || n.Weak || l.oldFP(source, n.Name) != "" {
		return false
	}
	most := uint64(0)
	for _, src := range slices.Sorted(maps.Keys(l.objects)) {
		if f := l.objects[src]; src != source && strong(f, n.Name) {
			if o := f.Defs[n.Name].Atom; tentative(n) && o.Kind != obj.Text {
				most = max(most, o.Size)
				continue
			}
			l.twice = true
			l.reason("%s is in %s and in %s, and only one of them can be part of the program", n.Name, filepath.Base(src), filepath.Base(source))
			l.also = append(l.also, src)
			return true
		}
	}
	if most > 0 && most < a.Size && l.Globals[n.Name] != nil {
		l.reason("the size of %s changed", n.Name)
	}
	return false
}

// inherit gives a file the function or variable that another one had, or had
// itself as a static one, or as one that wasn't.
func (l *linker) inherit(from, to string, a *obj.Atom) *Known {
	name := a.Name()
	if a.Names[0].Weak || a.Kind == obj.ROData && !obj.IsVTable(name) && !obj.IsTypeInfo(name) || a.Kind == obj.Text && l.Optimised[from] || from != to && !l.matchedIn(Move{from, to}, l.file(to).Mentions(name)) {
		return nil
	}
	if l.bare == nil {
		l.bare = map[string]map[string]string{}
	}
	if l.bare[from] == nil {
		l.bare[from] = map[string]string{}
		for _, n := range slices.Sorted(maps.Keys(l.Locals[from])) {
			l.bare[from][Bare(n)] = n
		}
	}
	if n := l.bare[from][Bare(name)]; !has(l.objects[from], n, false) {
		if k := l.take(l.Locals[from], n, from, to, a); k != nil {
			return k
		}
	}
	for _, n := range spellings(Bare(name)) {
		if k := l.Globals[n]; k == nil || k.FP == "" || from == to && !has(l.Objects[from], n, true) { // or it's a library's
			continue
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(l.objects)), func(f *obj.File) bool { return has(f, n, true) }) {
			return l.take(l.Globals, n, from, to, a)
		}
	}
	return nil
}

// take gives a file what is under the name n in a table of the program.
func (l *linker) take(table map[string]*Known, n, from, to string, a *obj.Atom) *Known {
	name, global, k := a.Name(), a.Names[0].Global, table[n]
	if k == nil || !k.fits(a) {
		return nil
	}
	if l.reset[a] {
		l.reason("the layout of %s changed, and whether it is static, in the same save", name)
		return nil
	}
	l.checkNames(k, to, a)
	l.given[to] = with(l.given[to], name, k)
	if global {
		l.given[""] = with(l.given[""], name, k)
	}
	l.patch.commit = append(l.patch.commit, func() {
		delete(table, n)
		if o := l.table(to, global)[name]; global && o != nil && o != k {
			l.past.went = with(l.past.went, Gone{name, ""}, o)
		}
		l.table(to, global)[name] = k
		for _, s := range a.Names[1:] {
			if o := table[s.Name]; o != nil && o.Addr == k.Addr {
				delete(table, s.Name)
				l.table(to, s.Global)[s.Name] = o
			}
		}
		for _, s := range l.aliases[k.Addr] {
			t := l.table(s.source, s.source == "")
			if o := t[s.name]; o != nil && o != k && o.FP != "" && o.Addr == k.Addr && !a.Has(s.name) {
				delete(t, s.name)
			}
		}
		l.past.went = with(l.past.went, Gone{n, from}, k)
	})
	return k
}

// HasGlobal reports whether the program has a variable or function that isn't
// static, by its name in the source.
func (p *Program) HasGlobal(name string) bool {
	return slices.ContainsFunc(spellings(name), func(n string) bool { return p.Globals[n] != nil })
}

func has(f *obj.File, name string, global bool) bool {
	return defines(f, name) && f.Defs[name].Global == global
}

// spellings returns the symbols that bare makes a name of, if they aren't
// static.
func spellings(plain string) []string {
	path := strings.Split(plain, "::")
	switch {
	case len(path) > 1:
		plain = "_ZN"
		for _, n := range path {
			plain += fmt.Sprint(len(n), n)
		}
		plain += "E"
	case strings.HasPrefix(plain, "Z"):
		plain = "_" + plain
	}
	return []string{plain, "_" + plain}
}

// Bare returns a symbol without what says that it is static or in a namespace
// without a name.
func Bare(name string) string {
	s := strings.TrimLeft(name, "_")
	if s == name || !strings.HasPrefix(s, "Z") {
		return s
	}
	s = static.ReplaceAllString(strings.ReplaceAll(s, "12_GLOBAL__N_1", ""), "$1")
	rest := s[1:]
	if n, ok := strings.CutPrefix(rest, "N"); ok {
		rest = strings.TrimSuffix(n, "E")
	}
	var path []string
	for rest != "" {
		i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
		n, err := strconv.Atoi(rest[:max(i, 0)])
		if err != nil || i+n > len(rest) {
			return s
		}
		path, rest = append(path, rest[i:i+n]), rest[i+n:]
	}
	return strings.Join(path, "::")
}

var static = regexp.MustCompile(`L(\d)`)

// join makes a spare file part of the program.
func (l *linker) join(source string) {
	f := l.shelf[source]
	if f == nil || slices.Contains(l.patch.Joined, source) {
		return
	}
	for _, src := range l.patch.Joined {
		o := l.shelf[src]
		for _, n := range slices.Sorted(maps.Keys(f.Defs)) {
			if strong(f, n) && strong(o, n) && !tentative(f.Defs[n]) && !tentative(o.Defs[n]) {
				l.twice = true
				l.reason("%s is in %s, and only one of them can be part of the program", n, tell([]string{src, source}))
			}
		}
	}
	l.patch.Joined = append(l.patch.Joined, source)
	l.hooks(l.keep[source])
	if why := l.doubts[source]; why != "" {
		l.reason("%s", why)
	}
	l.startup(Change{Source: source, New: f})
	l.checkStack(&obj.File{}, f)
	l.checkCollected(source, &obj.File{}, f)
	l.checkNew(source, &obj.File{}, f)
	for _, a := range f.Atoms {
		// The save changed the program's weak one, but this one replaces it.
		if k := l.was(source, a); k != nil && l.edited[k] && l.placed[a] == nil && strong(f, a.Name()) {
			l.reason("%s changed, and is in %s too now", a.Name(), filepath.Base(source))
		}
		l.compare(source, f, a)
	}
	l.patch.keeps = append(l.patch.keeps, func() {
		if l.Objects[source] == f {
			return // it's live
		}
		l.Spare, l.Fresh = with(l.Spare, source, f), with(l.Fresh, source, true)
		for n := range f.Defs {
			if strong(f, n) && l.Globals[n] == nil {
				l.loose = with(l.loose, n, source)
			}
		}
	})
	l.patch.commit = append(l.patch.commit, func() {
		l.Objects[source] = f
		delete(l.Spare, source)
		delete(l.Fresh, source)
		maps.DeleteFunc(l.loose, func(_, src string) bool { return src == source })
		l.Program.leave(source, nil, types(f))
		l.point(source, f.Pointed())
	})
}

// hooks loads the functions to keep of a file that is part of the program.
func (l *linker) hooks(c Change) {
	for _, n := range c.Keep {
		if d := c.New.Defs[n]; l.table(c.Source, d.Global)[n] == nil {
			l.load(c.New, c.Source, d.Atom)
		}
	}
}
