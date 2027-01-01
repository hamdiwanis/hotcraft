package move

import (
	"errors"
	"fmt"
	"slices"
)

// word is an instruction as it is compared with the other version's: without
// what depends on where the code and its variables are.
func (f *Func) word(i int) string {
	in := &f.ins[i]
	k := in.key
	for o := in.off; o < in.end(); o++ {
		if r, ok := f.refs[uint64(o)]; ok {
			k += " " + r
		}
	}
	if s := in.frame; s != nil {
		if off, _, ok := f.slot(i); ok {
			k += fmt.Sprint(" ", f.name(in.off, off), " ", s.index)
		} else {
			k += fmt.Sprint(" ", s.sp, s.off)
		}
	}
	return k
}

// name returns the variable at a place in the frame, or "?".
func (f *Func) name(pc int, off int64) string {
	v := f.at(pc, off)
	if v == nil {
		i := slices.IndexFunc(f.vars, func(v *variable) bool { return v.holds(off) })
		if i < 0 {
			return "?"
		}
		v = f.vars[i]
	}
	return fmt.Sprint(v.name, "+", off-v.off)
}

// at returns the variable that code uses at a place in the frame, or nil.
func (f *Func) at(pc int, off int64) *variable {
	for _, v := range slices.Backward(f.vars) { // the innermost one
		if v.holds(off) && inside(v.scope, pc) {
			return v
		}
	}
	return nil
}

// setsUp reports whether an instruction belongs to the frame, not to a
// statement.
func (f *Func) setsUp(i int) bool {
	if i < f.setup {
		return true
	}
	if f.arm {
		if f.ins[i].guard || f.checks != nil && f.checks[i] || f.gnu && (f.ins[i].sp > 0 || f.ins[i].spSet) && f.leaves(i) {
			return true
		}
		off, s, ok := f.slot(i)
		return f.gnu && ok && (f.ins[i].loose && f.ins[i].n == 8 && off == 0 && f.ins[i].def == gpr(16) ||
			s.access == read && slices.ContainsFunc(f.saved, func(s saved) bool { return s.off == off }))
	}
	if f.is(i, 0xf3, 0x0f, 0x1e, 0xfa) { // endbr64, wherever a handler starts
		return true
	}
	if s := f.ins[i].frame; i == f.setup && s != nil && !s.sp && s.off == 16 && s.access == addr && f.ins[i].def == gpr(r10) {
		return true // gcc once thought of aligning the frame
	}
	for _, s := range f.saved {
		if off, _, ok := f.slot(i); ok && off == s.off || f.known[i] && f.sp[i] == s.off && f.ins[i].sp == 8 {
			return true // gets the register back
		}
	}
	if f.guard == nil {
		return false
	}
	// mov rax, fs:0x28; mov [guard], rax; xor eax, eax
	in := &f.ins[i]
	if off, _, ok := f.slot(i); in.guard || ok && off == f.guarded() {
		return true
	}
	return i > 0 && f.ins[i-1].frame == f.guard && f.is(i, 0x31, 0xc0) || f.checks[i]
}

// guarded returns the place of the stack protector's value.
func (f *Func) guarded() int64 {
	if f.guard.sp {
		return f.body + f.guard.off
	}
	return f.fp + f.guard.off
}

// maxEdits is how different two versions may be.
const maxEdits = 4000

var errDifferent = errors.New("too much of it changed")

// align pairs the instructions of a that are also in b. to[i] is the partner
// of a's instruction i, or -1; from is the same for b.
func align(a, b *Func) (to, from []int, err error) {
	words := func(f *Func) (w []string, at []int) {
		for _, i := range f.sequence() {
			if !f.setsUp(i) {
				w, at = append(w, f.word(i)), append(at, i)
			}
		}
		return w, at
	}
	x, xi := words(a)
	y, yi := words(b)
	to, from = slices.Repeat([]int{-1}, len(a.ins)), slices.Repeat([]int{-1}, len(b.ins))
	if err := common(x, y, func(i, j int) { to[xi[i]], from[yi[j]] = yi[j], xi[i] }); err != nil {
		return nil, nil, err
	}

	// An instruction is the same only if the same one follows. What was added
	// or removed there counts by itself.
	paired := func(f *Func, m []int) []int { // the first one from each on
		out := slices.Repeat([]int{-1}, len(f.ins)+1)
		last := -1
		for _, i := range slices.Backward(f.sequence()) {
			if m[i] >= 0 {
				last = i
			}
			out[i] = last
		}
		return out
	}
	na, nb := paired(a, to), paired(b, from)
	same := func(i, j int) bool {
		if i < 0 || j < 0 { // outside
			return i == j
		}
		i, j = na[i], nb[j]
		return i < 0 && j < 0 || i >= 0 && to[i] == j
	}
	var other []int
	for i, j := range to {
		if j < 0 {
			continue
		}
		p, q := &a.ins[i], &b.ins[j]
		jumps := p.flow == jump || p.flow == branch
		if jumps && !same(a.index(p.to), b.index(q.to)) || p.flow != jump && !p.final() && !same(i+1, j+1) {
			other = append(other, i)
		}
	}
	for _, i := range other {
		to[i], from[to[i]] = -1, -1
	}
	return to, from, nil
}

// sequence lists the instructions in an order that doesn't depend on where the
// compiler put each block: what follows without a jump comes first, exception
// handlers last.
func (f *Func) sequence() []int {
	var out []int
	seen := make([]bool, len(f.blocks))
	var later, pads []int
	chain := func(b int) {
		for b >= 0 && !seen[b] {
			seen[b] = true
			k := &f.blocks[b]
			for i := k.from; i < k.to; i++ {
				out = append(out, i)
			}
			if k.pad >= 0 {
				pads = append(pads, k.pad)
			}
			if k.to == k.from {
				return
			}
			target := -1
			last := &f.ins[k.to-1]
			if t := f.index(last.to); (last.flow == jump || last.flow == branch) && t >= 0 {
				target = f.of[t]
			}
			switch {
			case last.flow == jump:
				b = target
			case last.final():
				b = -1
			default:
				if b++; target >= 0 {
					if f.guard != nil && f.checks[k.to-1] {
						b, target = target, b // the function ends there
					}
					later = append(later, target)
				}
			}
			if b == len(f.blocks) {
				return
			}
		}
	}
	chain(0)
	for len(later)+len(pads) > 0 {
		from := &later
		if len(later) == 0 {
			from = &pads
		}
		b := (*from)[0]
		*from = (*from)[1:]
		chain(b)
	}
	for b := range f.blocks {
		chain(b)
	}
	return out
}

// common finds a longest common subsequence (Myers).
func common(x, y []string, pair func(i, j int)) error {
	n, m := len(x), len(y)
	limit := min(n+m, maxEdits)
	v := make([]int, 2*limit+3)
	zero := limit + 1
	var trace [][]int // the furthest points after each round, diagonals -d to d
	down := func(at func(int) int, k, d int) bool { return k == -d || k != d && at(k-1) < at(k+1) }
	for d := 0; d <= limit; d++ {
		for k := -d; k <= d; k += 2 {
			i := 0
			if d == 0 {
			} else if down(func(k int) int { return v[zero+k] }, k, d) {
				i = v[zero+k+1]
			} else {
				i = v[zero+k-1] + 1
			}
			for i < n && i-k < m && x[i] == y[i-k] {
				i++
			}
			v[zero+k] = i
			if i < n || i-k < m {
				continue
			}
			for j := i - k; ; d-- {
				pi, pj := 0, 0
				if d > 0 {
					was := func(k int) int { return trace[d-1][k+d-1] }
					if k = i - j; down(was, k, d) {
						k++
					} else {
						k--
					}
					pi = was(k)
					pj = pi - k
				}
				for i > pi && j > pj {
					i, j = i-1, j-1
					pair(i, j)
				}
				if d == 0 {
					return nil
				}
				i, j = pi, pj
			}
		}
		trace = append(trace, slices.Clone(v[zero-d:zero+d+1]))
	}
	return errDifferent
}
