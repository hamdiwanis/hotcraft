package link

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// holder is a variable that a file has no more, or that is new in it.
type holder struct {
	source string
	atom   *obj.Atom
	path   string // without the parameters of the function that it is in
	file   *obj.File
}

func (h holder) id() string {
	if n := h.atom.Names[0]; n.Global {
		return n.Name
	} else {
		return h.source + " " + n.Name
	}
}

func isVariable(a *obj.Atom) bool {
	return (a.Kind == obj.Data || a.Kind == obj.BSS || a.Kind == obj.TLS) && a.Name() != "" && !isGuard(a.Name()) && strings.TrimLeft(a.Name(), "_") != "tls_guard"
}

// isConstant reports whether an atom is a constant that other files can use.
func isConstant(a *obj.Atom) bool {
	return a.Kind == obj.ROData && a.Name() != "" && !obj.IsVTable(a.Name()) && !obj.IsTypeInfo(a.Name()) && a.Names[0].Global && !a.Names[0].Weak
}

// path is mangle.Path, for C names too.
func path(name string) string {
	if s, ok := obj.Static(name); ok {
		name = s
	}
	if p := mangle.Path(name); p != "" {
		return p
	}
	step := func(s string) string {
		s = strings.TrimLeft(s, "_")
		return fmt.Sprint("::", len(s), s)
	}
	if v, fn, ok := strings.Cut(name, "@"); ok {
		return "Z" + step(fn) + "E" + step(v)
	}
	return step(name)
}

// wraps reports whether two paths only differ in a namespace, a class or a
// function around the name.
func wraps(a, b string) bool {
	i, j := strings.Index(a, "::"), strings.Index(b, "::")
	return i >= 0 && j >= 0 && (strings.HasSuffix(a, b[j:]) || strings.HasSuffix(b, a[i:]))
}

// values finds the new place of variables that are in another file now, or in a
// function with other parameters. If it isn't clear which one is which, their
// values would be lost.
func (l *linker) values() {
	files, has := map[string]*obj.File{}, map[*Known]bool{}
	for _, c := range l.changes {
		if c.New != nil {
			files[c.Source] = c.New
		}
	}
	for src, f := range l.shelf {
		if l.keep[src].New != nil && l.fresh(src) {
			files[src] = f
		}
	}
	for _, t := range l.given {
		for _, k := range t {
			has[k] = true
		}
	}
	names := map[string]map[string]bool{} // by source, without what says that they are static
	bare := func(source string, f *obj.File) map[string]bool {
		if f == nil {
			return nil
		}
		if names[source] == nil {
			names[source] = map[string]bool{}
			for _, a := range f.Atoms {
				if isVariable(a) || a.Kind == obj.ROData && len(a.Names) > 0 {
					for _, n := range a.Names {
						names[source][Bare(n.Name)] = true
					}
				}
			}
		}
		return names[source]
	}
	exported := func(n *obj.Sym) bool {
		is := func(f *obj.File) bool { return defines(f, n.Name) && f.Defs[n.Name].Global }
		return n.Global && (slices.ContainsFunc(slices.Collect(maps.Values(l.objects)), is) || slices.ContainsFunc(slices.Collect(maps.Values(files)), is))
	}
	var gone, came []holder
	for _, c := range l.changes {
		for _, a := range l.Objects[c.Source].Atoms {
			if !isVariable(a) || bare(c.Source, c.New)[Bare(a.Name())] || exported(a.Names[0]) {
				continue
			}
			if k := l.Program.find(c.Source, a); k != nil && !has[k] {
				gone = append(gone, holder{c.Source, a, path(a.Name()), l.Objects[c.Source]})
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(l.adrift)) {
		h := l.adrift[id]
		if k := l.Program.find(h.source, h.atom); k != nil && !has[k] && !exported(h.atom.Names[0]) && !slices.ContainsFunc(gone, func(g holder) bool { return g.id() == id }) {
			gone = append(gone, h)
		}
	}
	if len(gone) == 0 {
		return
	}
	for _, src := range slices.Sorted(maps.Keys(files)) {
		old := bare("old "+src, l.Objects[src])
		for _, a := range files[src].Atoms {
			if isVariable(a) && !old[Bare(a.Name())] && l.find(src, a) == nil {
				came = append(came, holder{src, a, path(a.Name()), files[src]})
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(l.shelf)) {
		if files[src] != nil || !l.fresh(src) || l.clash(src) != "" {
			continue
		}
		for _, a := range l.shelf[src].Atoms {
			if isVariable(a) && strong(l.shelf[src], a.Name()) && l.find(src, a) == nil && l.needs(a.Name()) {
				came = append(came, holder{src, a, path(a.Name()), l.shelf[src]})
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(l.objects)) { // nothing used it yet
		for _, a := range l.objects[src].Atoms {
			if files[src] == nil && isVariable(a) && strong(l.objects[src], a.Name()) && l.find(src, a) == nil && !l.absent[src][a.Name()] {
				came = append(came, holder{src, a, path(a.Name()), l.objects[src]})
			}
		}
	}
	for _, inside := range []bool{true, false} {
		all := slices.Clone(gone)
		gone = slices.DeleteFunc(gone, func(g holder) bool { return l.settled(g, all, came, inside) })
	}
}

// outlive finds the variables that nothing uses, while a file has a static one of the same
// name. If that isn't static anymore, it is the one to go on with.
func (l *linker) outlive() {
	check := func(a *obj.Atom, stays bool) {
		if !isVariable(a) || a.Names[0].Global || stays {
			return
		}
		names := spellings(Bare(a.Name()))
		if path, ok := strings.CutPrefix(static.ReplaceAllString(a.Name(), "$1"), "__Z"); ok && a.Kind == obj.TLS {
			names = append(names, "__ZTW"+path) // on macOS, other files only see this function
		}
		for _, n := range names {
			if l.Globals[n] != nil && !l.used(n) {
				l.outlived = with(l.outlived, n, true)
			}
		}
	}
	for _, c := range l.changes {
		for _, a := range l.Objects[c.Source].Atoms {
			if l.Program.find(c.Source, a) != nil {
				check(a, has(c.New, a.Name(), false))
			}
		}
	}
	for _, h := range l.adrift {
		if l.Program.find(h.source, h.atom) != nil {
			check(h.atom, false)
		}
	}
}

// used reports whether the code of the last save has a reference to a global variable.
func (l *linker) used(name string) bool {
	for _, p := range append([]*linker{l}, l.peers...) {
		for _, f := range p.Objects {
			var v *obj.Atom
			if d := f.Defs[name]; d != nil && d.Global {
				v = d.Atom
			}
			if refers(f, name) || v != nil && slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
				return a != v && slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool {
					return r.Sym != nil && r.Sym.Atom == v || r.Sub != nil && r.Sub.Atom == v
				})
			}) {
				return true
			}
		}
	}
	return false
}

// members lists the program's files, with the new ones of this save.
func (l *linker) members() []string {
	files := slices.Concat(slices.Collect(maps.Keys(l.objects)), l.patch.Joined)
	for _, m := range l.patch.Moves {
		files = append(files, m.To)
	}
	return files
}

// needs reports whether a file of the program uses a name that none of them defines.
func (l *linker) needs(name string) bool {
	files, uses := l.members(), false
	for _, src := range files {
		f := l.file(src)
		if defines(f, name) {
			return false
		}
		uses = uses || f != nil && refers(f, name)
	}
	return uses
}

// adopted has the program take a new file that defines a variable which no other one
// defines anymore.
func (l *linker) adopted() {
	list := slices.Collect(maps.Values(l.adrift))
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		for _, a := range old.Atoms {
			if (isVariable(a) || isConstant(a)) && !defines(c.New, a.Name()) && l.Program.find(c.Source, a) != nil {
				list = append(list, holder{c.Source, a, path(a.Name()), old})
			}
		}
	}
	for _, h := range list {
		if n := h.atom.Names[0]; n.Global && !n.Weak && l.needs(n.Name) {
			if to := l.homes(n.Name, true); len(to) == 1 {
				l.join(to[0])
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(l.shelf)) { // the program may still have one from before
		if !l.fresh(src) {
			continue
		}
		for _, a := range l.shelf[src].Atoms {
			if (isVariable(a) || isConstant(a)) && a.Names[0].Global && strong(l.shelf[src], a.Name()) && l.Globals[a.Name()] != nil && l.needs(a.Name()) {
				if to := l.homes(a.Name(), true); len(to) == 1 {
					l.join(to[0])
				}
			}
		}
	}
	l.waits = list
}

// strand notes the variables that still wait for a file: the program uses them, or a
// function that waits too. Nobody misses the others.
func (l *linker) strand() {
	l.patch.commit = append(l.patch.commit, func() {
		l.adrift = map[string]holder{}
		if len(l.waits) == 0 {
			return
		}
		reached := l.reached()
		for _, h := range l.waits {
			if k := l.Program.find(h.source, h.atom); k != nil && reached[k.Addr] {
				l.adrift[h.id()] = h
			}
		}
	})
}

// reached returns the addresses of what no file defines anymore, but the program's files or
// other modules use, themselves or through others of these.
func (l *linker) reached() map[uint64]bool {
	uses := map[uint64][]uint64{}
	for _, t := range append(slices.Collect(maps.Values(l.Locals)), l.Globals) {
		for _, k := range t {
			uses[k.Addr] = append(uses[k.Addr], k.uses...)
		}
	}
	out := map[uint64]bool{}
	var reach func(at uint64)
	reach = func(at uint64) {
		if !out[at] {
			out[at] = true
			for _, to := range uses[at] {
				reach(to)
			}
		}
	}
	for fn := range l.homeless {
		if k := l.Globals[fn]; k != nil && (k.Bind != "" || k.Open || l.wanted(fn)) {
			reach(k.Addr)
		}
	}
	files, seen := l.members(), map[string]bool{}
	for _, src := range files {
		f := l.file(src)
		if f == nil {
			continue
		}
		for _, a := range f.Atoms {
			for _, r := range a.Relocs {
				for _, s := range []*obj.Sym{r.Sym, r.Sub} {
					if s == nil || s.Atom != nil || l.Globals[s.Name] == nil || seen[s.Name] {
						continue
					}
					seen[s.Name] = true
					if !slices.ContainsFunc(files, func(src string) bool { return defines(l.file(src), s.Name) }) {
						reach(l.Globals[s.Name].Addr)
					}
				}
			}
		}
	}
	return out
}

// wanted reports whether another module uses a name.
func (l *linker) wanted(name string) bool {
	return slices.ContainsFunc(l.peers, func(p *linker) bool {
		return slices.ContainsFunc(slices.Collect(maps.Values(p.Objects)), func(f *obj.File) bool { return refers(f, name) })
	})
}

// doubles notes new variables that a file has instead of another one's of the same name: its
// own began with the initial value, and the other one still has the last.
func (l *linker) doubles() {
	for _, pl := range l.order {
		a := pl.atom
		if !isVariable(a) || pl.by != nil || l.was(pl.source, a) != nil || strings.HasPrefix(path(a.Name()), "Z") {
			continue
		}
		name := Bare(a.Name())
		for _, n := range spellings(name) {
			_, src, d := l.defined(n)
			if d == nil || src == pl.source || !isVariable(d.Atom) || l.Globals[n] == nil {
				continue
			}
			old := l.Objects[pl.source]
			used := old != nil && refers(old, n) || slices.ContainsFunc(slices.Collect(maps.Keys(l.past.went)), func(g Gone) bool {
				return g.Source == pl.source && Bare(g.Name) == name && l.past.went[g] == l.Globals[n]
			})
			for _, m := range l.patch.Moves {
				f := l.Objects[m.From]
				used = used || m.To == pl.source && f != nil && (refers(f, n) || defines(f, n))
			}
			for fn := range l.homeless {
				k := l.Globals[fn]
				used = used || k != nil && defines(l.file(pl.source), fn) && slices.Contains(k.uses, l.Globals[n].Addr)
			}
			if used {
				l.patch.Doubles = append(l.patch.Doubles, Double{a.Name(), pl.source, src})
				break
			}
		}
	}
}

// settled gives the value of a variable to the new one that it is now, in the
// same file or in another. It reports false if there is none.
func (l *linker) settled(g holder, gone, came []holder, inside bool) bool {
	like := func(list []holder, h holder, same func(a, b string) bool) (out []holder) {
		for _, o := range list {
			if (o.source == h.source) == inside && same(o.path, h.path) && !slices.ContainsFunc(out, func(p holder) bool { return p.id() == o.id() }) {
				out = append(out, o)
			}
		}
		return out
	}
	came = slices.DeleteFunc(slices.Clone(came), func(h holder) bool { return l.find(h.source, h.atom) != nil })
	homes, clear := like(came, g, func(a, b string) bool { return a == b }), true
	if len(homes) == 0 {
		homes, clear = like(came, g, wraps), false
	}
	if len(homes) == 0 {
		return false
	}
	h := homes[0]
	if strings.HasPrefix(g.path, "Z") && clear {
		went, _, stays := l.functions(g, inside)
		_, new, had := l.functions(h, inside)
		if went == 0 && stays {
			return false // only the variable is gone
		}
		clear = went < 2 && new < 2 && (new == 1 || !had)
	}
	to := l.file(h.source)
	clear = clear && len(homes) == 1 && len(like(gone, h, func(a, b string) bool { return a == b })) == 1 && len(to.Mentions(h.atom.Name())) == 0
	if g.source != h.source {
		if !l.movable(g.source, h.source, g.atom.Name()) {
			return true
		}
	} else if l.Optimised[g.source] || l.plain[g.source] != nil {
		clear = false
	}
	was, is := g.file.Defs[guardOf(g.atom.Name())], to.Defs[guardOf(h.atom.Name())]
	if !clear || (was == nil) != (is == nil) {
		why := fmt.Sprintf("%s in %s may be the new %s in %s, and its value would be lost", g.atom.Name(), filepath.Base(g.source), h.atom.Name(), filepath.Base(h.source))
		if was == nil && is == nil && l.began(g) {
			l.patch.Unused = append(l.patch.Unused, why)
		} else {
			l.reason("%s", why)
		}
		return true
	}
	if g.atom.Size != h.atom.Size && l.JumpSize == 5 { // Mach-O doesn't say
		l.reason("the size of %s changed", h.atom.Name())
		return true
	}
	l.hand(g, h)
	if was != nil {
		l.hand(holder{g.source, was.Atom, "", g.file}, holder{h.source, is.Atom, "", h.file})
	}
	if m := (Move{g.source, h.source}); m.From != m.To && !slices.Contains(l.patch.Moves, m) {
		l.patch.Moves = append(l.patch.Moves, m)
	}
	return true
}

// began reports whether a static variable of a function still has its initial value.
func (l *linker) began(g holder) bool {
	a := g.atom
	if l.Holds == nil || !strings.HasPrefix(g.path, "Z") || a.Kind != obj.Data && a.Kind != obj.BSS || len(a.Relocs) > 0 {
		return false
	}
	value := make([]byte, a.Size)
	copy(value, a.Data)
	k := l.Program.find(g.source, a)
	return k != nil && a.Size > 0 && l.Holds(k, value)
}

// functions counts the functions around a variable that a save takes out or
// adds, and reports whether one of them stays.
func (l *linker) functions(h holder, inside bool) (went, came int, stays bool) {
	was, is := map[string]bool{}, map[string]bool{}
	add := func(out map[string]bool, f *obj.File) {
		if f == nil {
			return
		}
		for _, a := range f.Atoms {
			if n := a.Name(); a.Kind == obj.Text && n != "" && !obj.IsPart(n) && strings.HasPrefix(h.path, "Z"+path(n)+"E") {
				out[Bare(n)] = true
			}
		}
	}
	add(was, l.Objects[h.source])
	add(is, l.file(h.source))
	for n := range was {
		stays = stays || is[n]
	}
	if !inside {
		for _, c := range l.changes {
			add(was, l.Objects[c.Source])
			add(is, l.file(c.Source))
		}
		for src := range l.keep {
			add(is, l.file(src))
		}
		if len(was) == 1 && len(is) == 1 && !stays { // the function moved
			return 1, 1, false
		}
	}
	for n := range was {
		if !is[n] {
			went++
		}
	}
	for n := range is {
		if !was[n] {
			came++
		}
	}
	return went, came, stays
}

// hand gives a variable of the program to a new one, in each file that has it.
func (l *linker) hand(g, h holder) {
	for _, n := range g.atom.Names {
		table := l.table(g.source, n.Global)
		if table[n.Name] == nil {
			continue
		}
		l.take(table, n.Name, g.source, h.source, h.atom)
		if name := h.atom.Name(); h.atom.Names[0].Global {
			for src := range l.objects {
				if defines(l.objects[src], name) {
					l.given[src] = with(l.given[src], name, table[n.Name])
				}
			}
		}
		return
	}
}
