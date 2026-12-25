package image

import (
	"path/filepath"
	"slices"
)

// share notes the functions that the linker made one because their code was
// the same (--icf).
func (im *Image) share() {
	type use struct {
		name string
		unit int // -1 if it's exported
	}
	at := map[uint64][]use{}
	each := func(f func(u use, y Sym)) {
		for n, y := range im.Globals {
			if y.Func {
				f(use{n, -1}, y)
			}
		}
		for i, u := range im.units {
			for n, y := range u.syms {
				if y.Func && im.Globals[n].Addr != y.Addr { // macOS lists exported ones too
					f(use{n, i}, y)
				}
			}
		}
	}
	each(func(u use, y Sym) { at[y.Addr] = append(at[y.Addr], u) })
	each(func(u use, y Sym) {
		if len(at[y.Addr]) < 2 {
			return
		}
		for _, o := range at[y.Addr] {
			if o == u {
				continue
			}
			if u.unit >= 0 && o.unit >= 0 && o.unit != u.unit {
				o.name += " in " + filepath.Base(im.units[o.unit].path)
			}
			y.Also = append(y.Also, o.name)
		}
		slices.Sort(y.Also)
		if u.unit < 0 {
			im.Globals[u.name] = y
		} else {
			im.units[u.unit].syms[u.name] = y
		}
	})
}
