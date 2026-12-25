package link

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// checkOdd refuses changes that a jump from the old functions to the new ones
// can't make.
func (l *linker) checkOdd(source string, old, new *obj.File) {
	l.checkSections(old, new)
	l.checkAliases(old, new)
	l.checkStatics(source, old, new)
	l.checkNew(source, old, new)
}

// checkSections refuses changes in an ELF section with several functions or
// variables. Their places in it are those of the program.
func (l *linker) checkSections(old, new *obj.File) {
	places := func(p []*obj.Sym) (out []string) {
		for _, s := range p {
			out = append(out, fmt.Sprint(s.Name, " ", s.Off))
		}
		return out
	}
	for _, n := range slices.Sorted(maps.Keys(new.Defs)) {
		o, d := old.Defs[n], new.Defs[n]
		if o == nil || o.Atom == nil || d.Atom == nil {
			continue
		}
		was, is := old.Parts(o.Atom), new.Parts(d.Atom)
		switch {
		case was == nil && is == nil:
		case d.Atom.Kind == obj.Text:
			if old.Fingerprint(o.Atom) != new.Fingerprint(d.Atom) {
				l.reason("the section %s has several functions, and one of them changed", d.Atom.Section)
			}
		case o.Atom.Size != d.Atom.Size || !slices.Equal(places(was), places(is)):
			l.reason("the section %s has several variables, and they changed", d.Atom.Section)
		}
	}
}

// checkAliases refuses to let two names of one function or variable go apart,
// or two others together: the program calls them at one address.
func (l *linker) checkAliases(old, new *obj.File) {
	type place struct {
		atom *obj.Atom
		off  uint64
	}
	first := func(f *obj.File, other *obj.File) map[string]string {
		at := map[place]string{}
		out := map[string]string{}
		for _, n := range slices.Sorted(maps.Keys(f.Defs)) {
			if d, o := f.Defs[n], other.Defs[n]; d.Atom != nil && o != nil && o.Atom != nil {
				p := place{d.Atom, d.Off}
				if at[p] == "" {
					at[p] = n
				}
				out[n] = at[p]
			}
		}
		return out
	}
	was, is := first(old, new), first(new, old)
	for _, n := range slices.Sorted(maps.Keys(was)) {
		if was[n] != is[n] {
			l.reason("%s stands for something else now (an alias)", n)
		}
	}
}

// checkStatics refuses to add or remove one of several static variables with
// the same name in one function. Compilers number them, so it could get the
// value of another one.
func (l *linker) checkStatics(source string, old, new *obj.File) {
	count := func(f *obj.File) map[string]int {
		out := map[string]int{}
		for _, a := range f.Atoms {
			if a.Kind == obj.Text || a.Kind == obj.ROData {
				continue
			}
			if s, ok := obj.Static(a.Name()); ok {
				out[s]++
			}
		}
		return out
	}
	was, is := count(old), count(new)
	for _, a := range new.Atoms {
		if s, ok := obj.Static(a.Name()); ok && was[s] > 0 && is[s] > 0 && was[s] != is[s] {
			l.reason("there are several static variables like %s, and one was added or removed", a.Name())
		}
	}
}

// checkNew refuses a new function or variable if the program did without it,
// or uses the one of a library.
func (l *linker) checkNew(source string, old, new *obj.File) {
	fresh := map[string]*obj.Sym{}
	for n, d := range new.Defs {
		if d.Atom != nil && d.Global && old.Defs[n] == nil && l.Globals[n] == nil {
			fresh[n] = d
		}
	}
	if len(fresh) == 0 {
		return
	}
	for _, src := range slices.Sorted(maps.Keys(l.Objects)) {
		for _, a := range l.Objects[src].Atoms {
			for _, r := range a.Relocs {
				if r.Sym == nil || r.Sym.Atom != nil || fresh[r.Sym.Name] == nil || a.Name() != "" && l.Program.find(src, a) == nil {
					continue
				}
				if fresh[r.Sym.Name].Weak && !r.Sym.Weak && (strings.HasPrefix(r.Sym.Name, "_Z") || strings.HasPrefix(r.Sym.Name, "__Z")) {
					continue // a template or an inline function is the same one in the library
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
	case k.Picks || slices.ContainsFunc(a.Names, func(s *obj.Sym) bool { return s.Picks }):
		l.reason("%s ran at startup, to pick a function (ifunc or target_clones)", a.Name())
	case k.merged(a) != "":
		l.reason("%s and %s are one function in the program: the linker merged them (--icf)", a.Name(), k.merged(a))
	case constructor(f, a):
		l.reason("%s ran at startup (a constructor function), and changed", a.Name())
	case a.KeepsLabels(l.JumpSize == 4):
		l.reason("%s may keep addresses of its labels (&&label), which are in its old code", a.Name())
	default:
		return true
	}
	return false
}

// merged returns the name of another function that has the same code in the
// program, but not in the source.
func (k *Known) merged(a *obj.Atom) string {
	for _, n := range k.Also {
		plain, _, _ := strings.Cut(n, ".") // f.localalias is gcc's
		if !slices.ContainsFunc(a.Names, func(s *obj.Sym) bool { return s.Name == n || s.Name == plain }) {
			return n
		}
	}
	return ""
}

func constructor(f *obj.File, fn *obj.Atom) bool {
	return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
		return a.Kind == obj.Init && !strings.Contains(a.Section, "fini") && !strings.Contains(a.Section, "term") &&
			slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Sym != nil && r.Sym.Atom == fn })
	})
}

// checkPlace refuses a variable that doesn't fit where it is. The debug
// information doesn't have those that compilers make.
func (l *linker) checkPlace(k *Known, source string, a *obj.Atom) {
	if l.JumpSize != 5 || a.Kind == obj.Text || a.Kind == obj.ROData {
		return // Mach-O doesn't say how large and how aligned they are
	}
	l.checkSize(source, a)
	if d := l.Objects[source].Defs[a.Name()]; a.Kind != obj.TLS && d != nil && d.Atom != nil && d.Atom.Align < a.Align && k.Addr%a.Align != 0 {
		l.reason("%s has to be at a multiple of %d now", a.Name(), a.Align)
	}
}

// labels reports whether data is the table of labels that a function jumps to.
// Each version of the function needs its own.
func labels(t, fn *obj.Atom) bool { return fn.Kind == obj.Text && t.Labels(fn) }

func (l *linker) checkStack(old, new *obj.File) {
	if new.ExecStack && !old.ExecStack && !l.ExecStack {
		l.reason("the address of a nested function is used, and the program can't run code on its stack")
	}
}

func picked(name string) error {
	return fmt.Errorf("%s is one of several functions, picked at startup (ifunc or target_clones)", name)
}

// wrapped is the error for a function that calls may go around.
func (l *linker) wrapped(name string) error {
	if k := l.Globals["__wrap_"+name]; k != nil {
		return fmt.Errorf("the program has __wrap_%s, so the linker may have calls of %s go there (--wrap)", name, name)
	}
	return nil
}

// labelsMoved reports whether a variable is the table of labels of a function
// that changed, which gets a new table.
func (l *linker) labelsMoved(source string, t *obj.Atom, f *obj.File) bool {
	return slices.ContainsFunc(t.Relocs, func(r obj.Reloc) bool {
		fn := r.Sym.Atom
		return fn != nil && labels(t, fn) && l.oldFP(source, fn.Name()) != f.Fingerprint(fn)
	})
}

// checkOnce notes the static variables of a changed function that are set up
// in another way now. The program has them already.
func (l *linker) checkOnce(source string, f *obj.File, fn *obj.Atom) {
	old := l.Objects[source]
	if old == nil || old.Defs[fn.Name()] == nil || old.Defs[fn.Name()].Atom == nil {
		return
	}
	was, is := old.Once(old.Defs[fn.Name()].Atom), f.Once(fn)
	for _, g := range slices.Sorted(maps.Keys(is)) {
		if n := strings.Replace(g, "_ZGV", "_Z", 1); was[g] != "" && was[g] != is[g] && !slices.Contains(l.patch.Kept, n) {
			l.patch.Kept = append(l.patch.Kept, n)
		}
	}
}
