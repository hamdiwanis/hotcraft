package obj

import (
	"encoding/binary"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// place is an instruction: of a function or of one of its parts.
type place struct {
	atom *Atom
	at   int
}

type step struct {
	place
	kind x86.Kind
	size int
	to   place // of a jump, if its atom isn't nil
	call *Sym
}

func (f *File) decode(b []byte) (in x86.Inst, ok bool) {
	if !f.arm64 {
		return x86.Decode(b)
	}
	if len(b) < 4 {
		return in, false
	}
	w := binary.LittleEndian.Uint32(b)
	rel := func(shift, bits int) int64 {
		return int64(int32(w<<(32-shift-bits)))>>(32-bits)*4 - 4
	}
	in.Len = 4
	switch {
	case w&0xfc000000 == 0x14000000:
		in.Kind, in.Rel = x86.Jump, rel(0, 26)
	case w&0xfc000000 == 0x94000000:
		in.Kind, in.Rel = x86.Call, rel(0, 26)
	case w&0xff000000 == 0x54000000, w&0x7e000000 == 0x34000000: // b.cond, cbz, cbnz
		in.Kind, in.Rel = x86.JumpIf, rel(5, 19)
	case w&0x7e000000 == 0x36000000: // tbz, tbnz
		in.Kind, in.Rel = x86.JumpIf, rel(5, 14)
	case w&0xfe000000 == 0xd6000000:
		in.Kind = [4]x86.Kind{x86.JumpAny, x86.CallAny, x86.Return, x86.Other}[w>>21&3]
	}
	return in, true
}

// steps lists the instructions of a function and its parts, if it knows them all.
func (f *File) steps(a *Atom) (out []step, ok bool) {
	atoms := []*Atom{a}
	for i := 0; i < len(atoms); i++ {
		a := atoms[i]
		rs := a.Relocs
		for at := 0; at < len(a.Data); {
			in, ok := f.decode(a.Data[at:])
			if !ok {
				return nil, false
			}
			s := step{place: place{a, at}, kind: in.Kind, size: in.Len}
			at += in.Len
			var r *Reloc
			for len(rs) > 0 && rs[0].Off < uint64(at) {
				r, rs = &rs[0], rs[1:]
			}
			if r != nil && r.Sym.Atom != nil && r.Sym.Atom.Kind == Text && IsPart(r.Sym.Atom.Name()) && !slices.Contains(atoms, r.Sym.Atom) {
				atoms = append(atoms, r.Sym.Atom)
			}
			switch in.Kind {
			case x86.Jump, x86.JumpIf, x86.Call:
				if r == nil {
					s.to = place{a, at + int(in.Rel)}
					break
				}
				off := int64(r.Sym.Off) + r.Add
				if r.Kind != Call26 {
					off += 4
				}
				if t := r.Sym.Atom; t != nil && slices.Contains(atoms, t) && (t != a || off != 0 || in.Kind != x86.Call) {
					s.to = place{t, int(off)}
				} else {
					s.call = r.Sym
				}
			case x86.CallAny, x86.JumpAny:
				if r != nil && (r.Sym.Atom == nil || r.Sym.Atom.Kind == Text) {
					s.call = r.Sym // through a pointer that the linker fills in
				}
			}
			out = append(out, s)
		}
	}
	return out, true
}

// Again reports whether a function can go back to its first instruction. There,
// a register that it doesn't use may no longer have an argument.
func (f *File) Again(a *Atom) bool {
	steps, ok := f.steps(a)
	return !ok || slices.Contains(f.Cases(a), 0) || slices.ContainsFunc(steps, func(s step) bool {
		return s.to == place{a, 0} && s.kind != x86.Call
	})
}

// Restarts is Again for the code of a linked function that no object file shows. It also
// returns true if that isn't sure.
func (f *File) Restarts(code []byte) bool {
	for at := 0; at < len(code); {
		in, ok := f.decode(code[at:])
		if !ok || in.Kind == x86.JumpAny {
			return true
		}
		at += in.Len
		if to := int64(at) + in.Rel; (in.Kind == x86.Jump || in.Kind == x86.JumpIf) && (to <= 0 || to >= int64(len(code))) {
			return true
		}
	}
	return len(code) == 0
}

// Stays reports whether a function surely never returns to its caller.
func (f *File) Stays(a *Atom) bool {
	steps, ok := f.steps(a)
	tables := len(f.Cases(a)) > 0
	return ok && !slices.ContainsFunc(steps, func(s step) bool {
		return s.kind == x86.Return || s.kind == x86.JumpAny && s.call == nil && !tables || s.kind != x86.Call && s.kind != x86.CallAny && s.call != nil && !NeverReturns(s.call)
	})
}

// Effects says whether a function surely writes to a variable that isn't on its
// stack, and what it calls: nil if that is only known at run time.
func (f *File) Effects(a *Atom) (writes bool, calls []*Sym) {
	steps, _ := f.steps(a)
	tables := len(f.Cases(a)) > 0
	seen := map[*Atom]bool{}
	for _, s := range steps {
		if s.call != nil || s.kind == x86.CallAny || s.kind == x86.JumpAny && !tables {
			calls = append(calls, s.call)
		}
		if !seen[s.atom] {
			seen[s.atom] = true
			writes = writes || f.stores(s.atom)
		}
	}
	return writes, calls
}

// Leads reports whether a function calls what a pointer leads to, as far as its
// instructions are known.
func (f *File) Leads(a *Atom) bool {
	steps, ok := f.steps(a)
	tables := len(f.Cases(a)) > 0
	return !ok || slices.ContainsFunc(steps, func(s step) bool {
		return s.call == nil && (s.kind == x86.CallAny || s.kind == x86.JumpAny && !tables)
	})
}

func (f *File) stores(a *Atom) bool {
	var starts map[uint64]uint64
	if !f.arm64 {
		starts = a.instructions()
	}
	return slices.ContainsFunc(a.Relocs, func(r Reloc) bool {
		if t := r.Sym.Atom; t != nil && (t.Kind == Text || t.Kind == ROData) {
			return false
		}
		if f.arm64 {
			w := binary.LittleEndian.Uint32(a.Data[r.Off:])
			return r.Kind == PageOff12 && w&0x3b000000 == 0x39000000 && w>>22&3 == 0
		}
		from, ok := starts[r.Off]
		return ok && r.Kind == PCRel32 && writes(a.Data[from:r.Off])
	})
}

// writes is for x86-64, and b ends before the operand's address.
func writes(b []byte) bool {
	if load, store := access(b); !load || !store {
		return store
	}
	for len(b) > 0 && (b[0]&0xf0 == 0x40 || slices.Contains([]byte{0x66, 0xf0, 0xf2, 0xf3}, b[0])) {
		b = b[1:]
	}
	if len(b) != 2 {
		return false
	}
	op, more := b[0], b[1]>>3&7
	switch {
	case op < 0x38 && op&7 <= 1, op >= 0x80 && op <= 0x83, op&0xfe == 0xfe && more <= 1, op&0xfe == 0xf6:
		return true
	case op&0xfe == 0xc0, op >= 0xd0 && op <= 0xd3:
		return true
	}
	return false
}

// Past returns the pieces of a function, from the first to the last instruction,
// that don't call one of these again in the loop they are in: the compiler may
// have moved the call out of it. parts says whether its parts have such pieces.
func (f *File) Past(a *Atom, call func(*Sym) bool) (pieces [][2]uint64, parts bool) {
	all := [][2]uint64{{0, max(a.Size, 1) - 1}}
	steps, ok := f.steps(a)
	if !ok {
		if slices.ContainsFunc(Calls(a), func(t *Atom) bool { return call(t.Names[0]) }) {
			return all, true
		}
		return nil, false
	}
	index := map[place]int{}
	var sites []int
	jumps := 0
	for i, s := range steps {
		index[s.place] = i
		if s.call != nil && call(s.call) {
			sites = append(sites, i)
		}
		if s.kind == x86.JumpAny && s.call == nil {
			jumps++
		}
	}
	if len(sites) == 0 {
		return nil, false
	}
	next, before := make([][]int, len(steps)), make([][]int, len(steps))
	edge := func(from int, to place) {
		if t, known := index[to]; known {
			next[from], before[t] = append(next[from], t), append(before[t], from)
		} else {
			ok = false
		}
	}
	for i, s := range steps {
		if s.to.atom != nil && s.kind != x86.Call {
			edge(i, s.to)
		}
		ends := s.call != nil && NeverReturns(s.call)
		if after := (place{s.atom, s.at + s.size}); s.kind != x86.Jump && s.kind != x86.JumpAny && s.kind != x86.Return && !ends && after.at < len(s.atom.Data) {
			edge(i, after)
		}
		if s.kind == x86.JumpAny && s.call == nil && jumps == 1 {
			for _, c := range f.Cases(a) {
				edge(i, place{a, int(c)})
			}
		}
	}
	if !ok {
		return all, true
	}
	loop, good, ok := loops(next, before)
	if !ok {
		return all, true
	}
	for _, s := range sites {
		reach := back(before, s, -1)
		for i := range good {
			if loop[i] != nil {
				good[i] = good[i] && loop[i][s]
			} else {
				good[i] = good[i] && reach[i]
			}
		}
	}
	for i, s := range steps {
		switch {
		case good[i]:
		case s.atom != a:
			parts = true
		case i > 0 && !good[i-1] && steps[i-1].atom == a:
			pieces[len(pieces)-1][1] = uint64(s.at)
		default:
			pieces = append(pieces, [2]uint64{uint64(s.at), uint64(s.at)})
		}
	}
	return pieces, parts
}

// back returns the steps that lead to from, without going past stop.
func back(before [][]int, from, stop int) map[int]bool {
	in := map[int]bool{from: true}
	for todo := []int{from}; len(todo) > 0; {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if i == stop {
			continue
		}
		for _, p := range before[i] {
			if !in[p] {
				in[p] = true
				todo = append(todo, p)
			}
		}
	}
	return in
}

// loops returns the innermost loop of each step, and which steps can be
// reached. It returns false if a loop has more than one entrance.
func loops(next, before [][]int) (inner []map[int]bool, used []bool, ok bool) {
	order, number := walk(next)
	above := make([]int, len(next)) // the nearest step that every way to this one goes through
	for i := range above {
		above[i] = -1
	}
	if len(order) == 0 {
		return nil, nil, false
	}
	above[0] = 0
	for changed := true; changed; {
		changed = false
		for _, i := range order {
			if i == 0 {
				continue
			}
			is := -1
			for _, p := range before[i] {
				if above[p] < 0 {
					continue
				}
				if is < 0 {
					is = p
				}
				for p != is {
					for number[p] > number[is] {
						p = above[p]
					}
					for number[is] > number[p] {
						is = above[is]
					}
				}
			}
			if above[i] != is {
				above[i], changed = is, true
			}
		}
	}
	bodies := map[int]map[int]bool{}
	for _, i := range order {
		for _, head := range next[i] {
			if number[head] > number[i] {
				continue
			}
			up := i
			for number[up] > number[head] {
				up = above[up]
			}
			if up != head {
				return nil, nil, false
			}
			if bodies[head] == nil {
				bodies[head] = map[int]bool{}
			}
			for b := range back(before, i, head) {
				bodies[head][b] = true
			}
		}
	}
	inner, used = make([]map[int]bool, len(next)), make([]bool, len(next))
	for _, i := range order {
		used[i] = true
	}
	for _, body := range bodies {
		for i := range body {
			if inner[i] == nil || len(body) < len(inner[i]) {
				inner[i] = body
			}
		}
	}
	return inner, used, true
}

// walk lists the steps that can be reached in reverse postorder, and says where
// each is in that list.
func walk(next [][]int) (order, number []int) {
	number = make([]int, len(next))
	for i := range number {
		number[i] = -1
	}
	if len(next) == 0 {
		return nil, number
	}
	type visit struct{ at, edge int }
	seen := make([]bool, len(next))
	seen[0] = true
	for stack := []visit{{0, 0}}; len(stack) > 0; {
		v := &stack[len(stack)-1]
		if v.edge < len(next[v.at]) {
			t := next[v.at][v.edge]
			v.edge++
			if !seen[t] {
				seen[t] = true
				stack = append(stack, visit{t, 0})
			}
			continue
		}
		order = append(order, v.at)
		stack = stack[:len(stack)-1]
	}
	slices.Reverse(order)
	for n, i := range order {
		number[i] = n
	}
	return order, number
}

// NeverReturns reports whether a library function ends the program or throws.
func NeverReturns(s *Sym) bool { return s.Atom == nil && ends.MatchString(s.Name) }

var ends = regexp.MustCompile(`^_*(abort|quick_exit|[eE]xit|assert_(fail|rtn)|(stack_)?chk_fail|Unwind_Resume|cxa_(throw|rethrow|bad_cast|bad_typeid|pure_virtual|throw_bad_array_new_length)` +
	`|clang_call_terminate|(sig)?longjmp(_chk)?|pthread_exit|ZN?St(3__1)?\d+(__throw_.*|terminatev))$`)

// Pure reports whether a library function changes at most the memory it gets.
func Pure(s *Sym) bool {
	return s.Atom == nil && pure.MatchString(strings.TrimPrefix(s.Name, "_"))
}

var pure = regexp.MustCompile(`^(str(len|nlen|n?cmp|r?chr|str|spn|cspn|pbrk|n?casecmp|coll|chrnul)|mem(cmp|r?chr|mem)|bcmp|rawmemchr|r?index|ffsl{0,2}|l{0,2}abs|imaxabs|l{0,2}div` +
	`|_aarch64_(cas|swp|ld)[a-z0-9_]*|_*(w?mem(p?cpy|move|set|ccpy)|(str|wcs|stp)n?(cpy|cat))(_chk)?|b(zero|copy)|frexp[fl]?|modf[fl]?|sincos[fl]?|remquo[fl]?` +
	`|wcs(len|nlen|n?cmp|r?chr|str|spn|cspn|pbrk)|wmem(cmp|chr)|ato(i|ll?|f)|(is|to)[a-z]{5,6}|_+(ctype|toupper|tolower)[a-z_]*` +
	`|(a?(sin|cos|tan)h?|atan2|exp(2|10|m1)?|log(2|10|1p|b)?|pow|sqrt|cbrt|hypot|fmod|remainder|drem|ldexp|scalbl?n|ceil|floor|trunc|l{0,2}r(int|ound)|nearbyint|round(even)?` +
	`|copysign|nextafter|nexttoward|fdim|fma|fmax|fmin|fabs|erfc?|[lt]gamma|significand|j[01n]|y[01n]|ilogb|nan|finite|isinf|isnan)[fl]?(_finite)?` +
	`|__(div|mod|mul|udiv|umod|add|sub|cmp|un?ord|eq|ne|l[te]|g[te]|float|fix|trunc|extend|popcount|c[lt]z|parity|bswap)[a-z0-9]*)$`)
