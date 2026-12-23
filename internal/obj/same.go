package obj

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

// Pair is two fingerprints of one function.
type Pair struct{ Is, As string }

// Same reports whether two compiles of the same source, made in different
// ways, are interchangeable. Their functions may come in another order, and
// clang uses what it knows of the earlier ones: it leaves out the handling of
// exceptions that a call can't throw, and lays out the stack differently. Such
// functions are returned, with b's fingerprint and a's. If something else
// differs, why says what.
func Same(a, b *File) (pairs map[string]Pair, why string) {
	pairs = map[string]Pair{}
	for _, f := range [2][2]*File{{a, b}, {b, a}} {
		for n, s := range f[0].Defs {
			if s.Atom != nil && f[1].Defs[n] == nil && !numberedByOrder(n) {
				return nil, "only one has " + n
			}
		}
	}
	for n, s := range b.Defs {
		o := a.Defs[n]
		if s.Atom == nil || o == nil || o.Atom == nil || numberedByOrder(n) {
			continue
		}
		is, as := b.Fingerprint(s.Atom), a.Fingerprint(o.Atom)
		if is == as {
			continue
		}
		if s.Atom.Kind != Text || !slices.Equal(b.uses(s.Atom), a.uses(o.Atom)) {
			return nil, n + " differs"
		}
		pairs[n] = Pair{is, as}
	}
	if !slices.Equal(a.Startup(), b.Startup()) {
		return nil, "the startup code differs"
	}
	return pairs, ""
}

// numberedByOrder reports whether a name holds a number that depends on the
// other functions in the file: startup functions, which are compared apart,
// and clang's exception tables, which follow from their function's code.
func numberedByOrder(name string) bool {
	return IsStartup(name) || strings.HasPrefix(strings.TrimLeft(name, "_"), "GCC_except_table")
}

// uses lists everything a function refers to, except for what only handles
// exceptions.
func (f *File) uses(a *Atom) []string {
	var out []string
	for _, r := range a.Relocs {
		n := strings.TrimLeft(r.Sym.Name, "_")
		if a := r.Sym.Atom; a != nil {
			n = strings.TrimLeft(a.Name(), "_")
		}
		if slices.Contains(unwinding, n) {
			continue
		}
		var b bytes.Buffer
		f.target(&b, a, r, r.Sym)
		if s := b.String(); !strings.HasPrefix(s, "self ") {
			out = append(out, fmt.Sprint(r.Kind, " ", s))
		}
	}
	slices.Sort(out)
	return slices.Compact(out) // cleaning up repeats calls
}

var unwinding = []string{"clang_call_terminate", "Unwind_Resume", "gxx_personality_v0", "cxa_begin_catch", "cxa_end_catch", "ZSt9terminatev"}

// Equate gives functions the fingerprint they have when compiled the other way.
func (f *File) Equate(pairs map[string]Pair) {
	for n, p := range pairs {
		if s := f.Defs[n]; s != nil && s.Atom != nil && f.Fingerprint(s.Atom) == p.Is {
			f.fps[s.Atom] = p.As
		}
	}
}

// Startup returns what a file does at startup, in any order: the order is in
// the function that calls the others.
func (f *File) Startup() []string {
	var out []string
	for _, a := range f.Atoms {
		if a.Kind == Text && IsStartup(a.Name()) {
			out = append(out, f.Fingerprint(a))
		}
	}
	slices.Sort(out)
	return out
}
