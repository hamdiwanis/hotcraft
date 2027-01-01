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
}

// NewRebuilt also gets the file as it is if no function expects anything about registers, or
// nil if that isn't known.
func NewRebuilt(file, careful *obj.File) *Rebuilt {
	r := &Rebuilt{file: file, leans: map[string]bool{}}
	same := func(a *obj.Atom) bool {
		if careful == nil {
			return false
		}
		s := careful.Defs[a.Name()]
		return s != nil && s.Atom != nil && careful.Fingerprint(s.Atom) == file.Fingerprint(a)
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

// past is obj's Past for the program's code of a function. ok is false if that isn't known.
func (r *Rebuilt) past(name string, call func(*obj.Sym) bool) (pieces [][2]uint64, parts, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := atomOf(r.file, name)
	if a == nil {
		return nil, true, false
	}
	pieces, parts = r.file.Past(a, call)
	return pieces, parts, true
}

// latest returns the code that a function has in place of that of the build, or nil.
type latest func(name string) (*obj.File, *obj.Atom)

// upset lists the functions that expect others to leave registers alone that new code may
// overwrite. In a library, others can take the place of global functions.
func (r *Rebuilt) upset(new latest, library bool) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := &usages{r, new, library, map[*obj.Atom]usage{}}
	upsets := map[string]bool{}
	var out []string
	for name, leans := range r.leans {
		if _, a := new(name); !leans || a != nil {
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
