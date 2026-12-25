package link

import (
	"maps"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// checkOdd refuses changes that a jump from the old functions to the new ones
// can't make.
func (l *linker) checkOdd(source string, old, new *obj.File) {
	l.checkNew(source, old, new)
}

// checkNew refuses a new function or variable if the program did without it,
// or uses the one of a library.
func (l *linker) checkNew(source string, old, new *obj.File) {
	fresh := map[string]bool{}
	for n, d := range new.Defs {
		if d.Atom != nil && d.Global && !d.Weak && old.Defs[n] == nil && l.Globals[n] == nil {
			fresh[n] = true
		}
	}
	if len(fresh) == 0 {
		return
	}
	for _, src := range slices.Sorted(maps.Keys(l.Objects)) {
		for _, a := range l.Objects[src].Atoms {
			for _, r := range a.Relocs {
				if r.Sym == nil || r.Sym.Atom != nil || !fresh[r.Sym.Name] || a.Name() != "" && l.Program.find(src, a) == nil {
					continue
				}
				if r.Sym.Weak {
					l.reason("the program was linked without %s, which is in %s now", r.Sym.Name, filepath.Base(source))
				} else {
					l.reason("%s is in %s now, and the program uses the one of a library", r.Sym.Name, filepath.Base(source))
				}
			}
		}
	}
}

// replaceable reports whether a function can jump to its new version.
func (l *linker) replaceable(k *Known, f *obj.File, a *obj.Atom) bool {
	switch {
	case k.Size != 0 && k.Size < l.JumpSize:
		l.reason("%s is too small to redirect", a.Name())
	case a.KeepsLabels(l.JumpSize == 4):
		l.reason("%s may keep addresses of its labels (&&label), which are in its old code", a.Name())
	default:
		return true
	}
	return false
}

// labels reports whether data is the table of labels that a function jumps to.
// Each version of the function needs its own.
func labels(t, fn *obj.Atom) bool { return fn.Kind == obj.Text && t.Labels(fn) }

// labelsMoved reports whether a variable is the table of labels of a function
// that changed, which gets a new table.
func (l *linker) labelsMoved(source string, t *obj.Atom, f *obj.File) bool {
	return slices.ContainsFunc(t.Relocs, func(r obj.Reloc) bool {
		fn := r.Sym.Atom
		return fn != nil && labels(t, fn) && l.oldFP(source, fn.Name()) != f.Fingerprint(fn)
	})
}
