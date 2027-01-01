package link

import (
	"sync"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Rebuilt is what an optimised file becomes with just the options of the build, if hcc's
// own give other code. gcc for arm64 reaches the variables of a file in another way with
// those. So nothing that hcc compiles shows where an instruction of the program is, or
// which registers a function of it expects others to leave alone.
type Rebuilt struct {
	mu    sync.Mutex // several programs can have the same file
	file  *obj.File
	leans map[string]bool // functions that expect such a thing
	lost  map[string]bool
}

// NewRebuilt also gets the file as it is if no function expects anything about registers, or
// nil if that isn't known. others are inline functions of which the program has another file's
// copy, and lost those that it doesn't have, or not under their name.
func NewRebuilt(file, careful *obj.File, others, lost map[string]bool) *Rebuilt {
	r := &Rebuilt{file: file, leans: map[string]bool{}, lost: lost}
	same := func(a *obj.Atom) bool {
		if careful == nil || others[a.Name()] {
			return false
		}
		s := careful.Defs[a.Name()]
		return careful == file || s != nil && s.Atom != nil && careful.Fingerprint(s.Atom) == file.Fingerprint(a)
	}
	for _, a := range file.Atoms {
		if a.Kind != obj.Text || a.Name() == "" || obj.IsPart(a.Name()) {
			continue
		}
		r.leans[a.Name()] = !same(a)
		for _, t := range a.Relocs {
			if p := t.Sym.Atom; p != nil && p.Kind == obj.Text && obj.IsPart(p.Name()) && !same(p) {
				r.leans[a.Name()] = true
			}
		}
	}
	return r
}

func atomOf(f *obj.File, name string) *obj.Atom {
	if s := f.Defs[name]; s != nil && s.Atom != nil && s.Atom.Kind == obj.Text {
		return s.Atom
	}
	return nil
}

// cameFrom shows look what the code of a function was compiled from, and where its instructions
// are. It returns false if that isn't known.
func (l *linker) cameFrom(source, name string, k *Known, look func(f *obj.File, a *obj.Atom, shifts []obj.Shift)) bool {
	f := l.Objects[source]
	if r := l.Rebuilt[source]; r != nil && l.original(k) {
		r.mu.Lock()
		defer r.mu.Unlock()
		f = r.file
	}
	a := atomOf(f, name)
	if a == nil {
		return false
	}
	var shifts []obj.Shift
	if l.original(k) && l.Optimised[source] {
		if l.Read == nil {
			return false
		}
		is := false
		if shifts, is = f.Shifts(a, l.Read(k.Addr, k.Size)); !is {
			return false
		}
	}
	look(f, a, shifts)
	return true
}

// leans reports whether code of the build expects functions that it calls to leave
// registers alone.
func (l *linker) leans(source, name string, k *Known) bool {
	r := l.Rebuilt[source]
	return r != nil && l.original(k) && r.leans[name]
}

// latest returns the code that a function has in place of that of the build, or nil.
type latest func(name string) (*obj.File, *obj.Atom)

// upset lists the functions that expect others to leave registers alone that new code may
// overwrite. In a library, others can take the place of global functions.
func (r *Rebuilt) upset(new latest, library bool) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := func(name string) (*obj.File, *obj.Atom) {
		if r.lost[name] {
			return nil, nil
		}
		return new(name)
	}
	u := &usages{r, now, library, map[*obj.Atom]usage{}}
	upsets := map[string]bool{}
	var out []string
	for name, leans := range r.leans {
		if _, a := now(name); !leans || a != nil {
			continue
		}
		for _, t := range obj.Calls(atomOf(r.file, name)) {
			n := t.Name()
			if _, ok := upsets[n]; !ok {
				upsets[n] = u.more(n)
			}
			if upsets[n] {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

type usage struct {
	surely, may obj.Registers
	calls       []*obj.Sym
}

type usages struct {
	*Rebuilt
	new     latest
	library bool
	known   map[*obj.Atom]usage
}

// more reports whether a function may overwrite more registers than it did in the build.
func (u *usages) more(name string) bool {
	changed := false
	_, now := u.all(name, func(n string) (*obj.File, *obj.Atom) {
		if f, a := u.new(n); a != nil {
			changed = true
			return f, a
		}
		return u.file, atomOf(u.file, n)
	})
	if !changed {
		return false
	}
	was, _ := u.all(name, func(n string) (*obj.File, *obj.Atom) { return u.file, atomOf(u.file, n) })
	return !now.Within(was)
}

// all is about a function and those that it calls. The compiler expects nothing of a call
// that may lead to another file.
func (u *usages) all(name string, code latest) (surely, may obj.Registers) {
	seen := map[string]bool{name: true}
	for todo := []string{name}; len(todo) > 0; {
		f, a := code(todo[0])
		todo = todo[1:]
		if a == nil {
			return surely, obj.AllRegisters
		}
		is, ok := u.known[a]
		if !ok {
			is.surely, is.may, is.calls = f.Written(a)
			u.known[a] = is
		}
		surely.Add(is.surely)
		may.Add(is.may)
		for _, c := range is.calls {
			switch {
			case c != nil && obj.NeverReturns(c):
			case c == nil || c.Atom == nil || c.Atom.Kind != obj.Text || c.Weak:
				return obj.AllRegisters, obj.AllRegisters
			default:
				if c.Global && u.library {
					may = obj.AllRegisters
				}
				if n := c.Atom.Name(); !seen[n] {
					seen[n] = true
					todo = append(todo, n)
				}
			}
		}
	}
	return surely, may
}
