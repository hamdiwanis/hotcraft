package link

import (
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// dropped is the fingerprint of a name that a function or variable had besides
// one that it still has. The program has what's there under the other one.
const dropped = "dropped"

// rename keeps the names of what the saved files have in step with what is live.
func (l *linker) rename() {
	saved := map[string]*obj.File{}
	for _, c := range l.funcs {
		saved[c.pl.source] = c.pl.file
	}
	for _, c := range l.changes {
		saved[c.Source] = c.New
		if old := l.Objects[c.Source]; old != nil {
			l.forget(c.Source, old, c.New)
		}
	}
	for source, f := range saved {
		if f == nil {
			continue
		}
		for _, a := range f.Atoms {
			if k := l.Program.find(source, a); k != nil && len(a.Names) > 1 && l.moved[k] == "" {
				l.agree(k, source, a)
			}
		}
	}
}

// forget drops second names that no file has any more.
func (l *linker) forget(source string, old, new *obj.File) {
	for _, a := range old.Atoms {
		if len(a.Names) < 2 {
			continue
		}
		stays := new != nil && slices.ContainsFunc(a.Names, func(n *obj.Sym) bool { return has(new, n.Name, n.Global) })
		for i, n := range a.Names {
			k := l.table(source, n.Global)[n.Name]
			switch {
			case k == nil || i == 0 && !stays || new != nil && has(new, n.Name, n.Global):
			case !n.Global:
				delete(l.Locals[source], n.Name)
			case !slices.ContainsFunc(slices.Collect(maps.Values(l.objects)), func(f *obj.File) bool { return has(f, n.Name, true) }):
				k.FP = dropped
			}
		}
	}
}

// agree has all names of an atom say the same about it.
func (l *linker) agree(k *Known, source string, a *obj.Atom) {
	for _, n := range a.Names {
		t := l.table(source, n.Global)
		switch o := t[n.Name]; {
		case o == nil && n.Global && !defines(l.Objects[source], n.Name):
			o := *k
			o.Added = !n.Hidden
			t[n.Name] = &o
		case o != nil && o != k && o.Addr == k.Addr:
			o.FP, o.Kind, o.since, o.jumps, o.spans = k.FP, k.Kind, k.since, k.jumps, k.spans
		}
	}
}
