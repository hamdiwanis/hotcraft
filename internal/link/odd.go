package link

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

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
