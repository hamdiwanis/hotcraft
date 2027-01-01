package obj

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Parts returns the functions or variables of an atom that holds more than
// one, in order. Only an ELF section that the source names does.
func (f *File) Parts(a *Atom) []*Sym {
	if f.parts == nil {
		f.parts = map[*Atom][]*Sym{}
		for _, s := range f.Defs {
			if s.Atom != nil {
				f.parts[s.Atom] = append(f.parts[s.Atom], s)
			}
		}
		for a, p := range f.parts {
			slices.SortFunc(p, func(a, b *Sym) int {
				return cmp.Or(cmp.Compare(a.Off, b.Off), strings.Compare(a.Name, b.Name))
			})
			if p[0].Off == p[len(p)-1].Off || IsStartup(p[0].Name) {
				delete(f.parts, a)
			}
		}
	}
	return f.parts[a]
}

var thunk = regexp.MustCompile(`^_ZT[hv]`)

// Thunk reports whether s is a thunk behind its function.
func (s *Sym) Thunk() bool { return s.Off > 0 && thunk.MatchString(s.Name) }

// Thunks returns what the functions behind the first one of a section do before
// they jump to it. gcc puts a virtual function's thunks there. It returns false
// if there is anything else.
func (f *File) Thunks(a *Atom) (map[string]string, bool) {
	out := map[string]string{}
	for _, s := range f.Parts(a) {
		if s.Off == 0 {
			continue
		}
		code, ok := f.before(a, s.Off)
		if !ok || !s.Thunk() {
			return nil, false
		}
		out[s.Name] = string(code)
	}
	return out, len(out) > 0 && len(a.Names) > 0
}

// before returns the code from a place on until a jump to the start.
func (f *File) before(a *Atom, from uint64) ([]byte, bool) {
	for at := from; at < uint64(len(a.Data)); {
		in, ok := x86.Decode(a.Data[at:])
		if f.arm64 {
			in, ok = branch(a.Data[at:])
		}
		next := at + uint64(in.Len)
		switch {
		case !ok || slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Off >= at && r.Off < next }):
			return nil, false
		case in.Kind == x86.Jump:
			return a.Data[from:at], int64(next)+in.Rel == 0
		case in.Kind != x86.Other && in.Kind != x86.Nop:
			return nil, false
		}
		at = next
	}
	return nil, false
}

// branch is x86.Decode for arm64. It only knows jumps, and what isn't a branch.
func branch(b []byte) (in x86.Inst, ok bool) {
	if len(b) < 4 {
		return in, false
	}
	switch w := le.Uint32(b); {
	case w&0xfc000000 == 0x14000000:
		return x86.Inst{Len: 4, Kind: x86.Jump, Rel: int64(int32(w<<6)>>4) - 4}, true
	default:
		return x86.Inst{Len: 4}, w&0x1c000000 != 0x14000000
	}
}

// Labels reports whether data holds the addresses of places inside a function:
// the table of a computed goto.
func (a *Atom) Labels(fn *Atom) bool {
	return a.Kind != Text && slices.ContainsFunc(a.Relocs, func(r Reloc) bool {
		return r.Kind == Abs64 && r.Sym != nil && r.Sym.Atom == fn && !r.Sym.Thunk() && int64(r.Sym.Off)+r.Add != 0
	})
}

// KeepsLabels reports whether a function jumps to an address that it may have
// put into memory itself: its code has both the address of a label and a jump
// to one.
func (a *Atom) KeepsLabels(arm bool) bool {
	jumps := false
	takes := slices.ContainsFunc(a.Relocs, func(r Reloc) bool { // clang has their addresses in a constant
		t := r.Sym.Atom
		return t != nil && t.Name() == "" && t.Labels(a)
	})
	if arm {
		for i := 0; i+4 <= len(a.Data); i += 4 {
			in := le.Uint32(a.Data[i:])
			jumps = jumps || in&0xfffffc1f == 0xd61f0000            // br
			takes = takes || in&0x9f000000 == 0x10000000 && in != 0 // adr
		}
		for _, r := range a.Relocs {
			takes = takes || r.Kind == Page21 && r.Sym.Atom == a
		}
		return a.Kind == Text && jumps && takes
	}
	for i := 0; i+2 <= len(a.Data); i++ {
		b := a.Data[i:]
		jumps = jumps || b[0] == 0xff && b[1]&0xf8 == 0xe0                     // jmp *reg
		if len(b) < 7 || b[0]&0xfb != 0x48 || b[1] != 0x8d || b[2]&0xc7 != 5 { // lea x(%rip), reg
			continue
		}
		if slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Off == uint64(i+3) }) {
			continue
		}
		if to := int64(i+7) + int64(int32(le.Uint32(b[3:]))); to > 0 && to < int64(len(a.Data)) {
			takes = true
		}
	}
	return a.Kind == Text && jumps && takes
}

// Enters returns a function that has the address of a place inside another one:
// gcc's nested functions can return a label of the one around them, or go to it.
func (f *File) Enters(fn *Atom) *Atom {
	for _, a := range f.Atoms {
		if a.Kind == Text && a != fn && a.Name() != "" && !IsPart(a.Name()) && slices.ContainsFunc(a.Relocs, func(r Reloc) bool {
			if r.Sym == nil || r.Sym.Atom != fn {
				return false
			}
			at := f.At(a, r, r.Sym)
			return at > 0 && at < int64(fn.Size) && !slices.ContainsFunc(f.Parts(fn), func(s *Sym) bool { return int64(s.Off) == at })
		}) {
			return a
		}
	}
	return nil
}

var nested = regexp.MustCompile(`E\d`)

// Static returns the name that a function's static variable shares with others
// of the function, in other blocks of it. They only differ in a number.
func Static(name string) (shared string, ok bool) {
	if IsLiteral(name) {
		return "", false
	}
	if v, fn, ok := strings.Cut(name, "@"); ok { // from nameStatics
		fn, _, _ = strings.Cut(fn, "#")
		for _, f := range []string{fn, strings.TrimPrefix(fn, "_")} { // macOS has the _ only in one of them
			if v, ok := strings.CutPrefix(v, f+"."); ok {
				return v + "@" + f, true
			}
		}
		return v + "@" + fn, true
	}
	if !strings.HasPrefix(strings.TrimLeft(name, "_"), "ZZ") {
		fn, v, ok := strings.Cut(name, ".") // clang's first one
		return v + "@" + fn, ok
	}
	at := nested.FindAllStringIndex(name, -1)
	for i := len(at) - 1; i >= 0; i-- {
		rest := name[at[i][0]+1:]
		digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
		n, err := strconv.Atoi(rest[:digits])
		if err != nil || digits+n > len(rest) {
			continue
		}
		if tail := rest[digits+n:]; tail == "" || another.MatchString(tail) {
			return strings.TrimSuffix(name, tail), true
		}
	}
	return "", false
}

// Does describes what a function does, with the initial values of its static
// variables. If it isn't in the file, all functions count.
func (f *File) Does(symbol string) string {
	h := sha256.New()
	of := func(a *Atom) string { return strings.Split(f.Fingerprint(a), " ")[0] }
	s := cmp.Or(f.Defs[symbol], f.Defs["_"+symbol]) // macOS
	for _, a := range f.Atoms {
		if a.Kind != Text || s != nil && s.Atom != a {
			continue
		}
		fmt.Fprintln(h, of(a))
		for _, r := range a.Relocs {
			if t := r.Sym.Atom; t != nil && (t.Kind == Data || t.Kind == BSS || t.Kind == TLS) {
				if _, ok := Static(t.Name()); ok {
					fmt.Fprintln(h, of(t))
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

var another = regexp.MustCompile(`^(_\d|__\d+_)$`)

// Once describes the code that sets up a function's static variables when it
// is reached first, by the variable's guard.
func (f *File) Once(fn *Atom) map[string]string {
	rs := slices.Clone(fn.Relocs)
	slices.SortStableFunc(rs, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
	out := map[string]string{}
	guard, last, from, first := "", "", uint64(0), 0
	for i, r := range rs {
		name := r.Sym.Name
		if r.Sym.Atom != nil {
			name = r.Sym.Atom.Name()
		}
		switch n := strings.TrimLeft(name, "_"); {
		case strings.HasPrefix(n, "ZGV"):
			last = name
		case n == "cxa_guard_acquire":
			guard, from, first = last, r.Off, i+1
		case n == "cxa_guard_release" && guard != "":
			h := &text{Writer: sha256.New()}
			h.Write(fn.Data[from:r.Off])
			for _, r := range rs[first:i] {
				fmt.Fprintf(h, "\n%d %d ", r.Off-from, r.Kind)
				f.target(h, fn, r, r.Sym)
			}
			out[guard], guard = h.sum(), ""
		}
	}
	return out
}

// Guards returns the guards that a function takes while it sets up its static
// variables. It returns false if there are others.
func (f *File) Guards(fn *Atom) (guards []*Sym, all bool) {
	takes := 0
	for _, r := range fn.Relocs {
		if strings.TrimLeft(r.Sym.Name, "_") == "cxa_guard_acquire" {
			if r.Kind != GOTPage21 { // another reference has the rest of its address
				takes++
			}
		} else if g := f.leadsTo(fn, r); g != nil && g.Atom.Kind != TLS && strings.HasPrefix(strings.TrimLeft(g.Name, "_"), "ZGV") && !slices.Contains(guards, g) {
			guards = append(guards, g)
		}
	}
	if takes == 0 {
		return nil, true
	}
	return guards, len(guards) >= takes
}

// leadsTo returns the variable that a reference is to, or nil. An assembler
// may count from the start of the section.
func (f *File) leadsTo(from *Atom, r Reloc) *Sym {
	t := r.Sym.Atom
	if t == nil || t.Kind == Text {
		return nil
	}
	if r.Sym.Name != "" {
		return r.Sym
	}
	at := f.At(from, r, r.Sym)
	for _, s := range append(slices.Clone(t.Names), f.Parts(t)...) {
		if int64(s.Off) == at {
			return s
		}
	}
	return nil
}
