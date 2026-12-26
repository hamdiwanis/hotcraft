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
				gone = append(gone, holder{c.Source, a, path(a.Name())})
			}
		}
	}
	if len(gone) == 0 {
		return
	}
	for _, src := range slices.Sorted(maps.Keys(files)) {
		old := bare("old "+src, l.Objects[src])
		for _, a := range files[src].Atoms {
			if isVariable(a) && !old[Bare(a.Name())] && l.find(src, a) == nil {
				came = append(came, holder{src, a, path(a.Name())})
			}
		}
	}
	for _, inside := range []bool{true, false} {
		all := slices.Clone(gone)
		gone = slices.DeleteFunc(gone, func(g holder) bool { return l.settled(g, all, came, inside) })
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
	if len(homes) == 0 && inside {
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
	was, is := l.Objects[g.source].Defs[guardOf(g.atom.Name())], to.Defs[guardOf(h.atom.Name())]
	if !clear || (was == nil) != (is == nil) {
		l.reason("%s in %s may be the new %s in %s, and its value would be lost", g.atom.Name(), filepath.Base(g.source), h.atom.Name(), filepath.Base(h.source))
		return true
	}
	if g.atom.Size != h.atom.Size && l.JumpSize == 5 { // Mach-O doesn't say
		l.reason("the size of %s changed", h.atom.Name())
		return true
	}
	l.hand(g, h)
	if was != nil {
		l.hand(holder{g.source, was.Atom, ""}, holder{h.source, is.Atom, ""})
	}
	if m := (Move{g.source, h.source}); m.From != m.To && !slices.Contains(l.patch.Moves, m) {
		l.patch.Moves = append(l.patch.Moves, m)
	}
	return true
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
