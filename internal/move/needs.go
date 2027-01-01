package move

import (
	"debug/dwarf"
	"slices"
)

// Needs reports whether a call may still use a pointer that is at a place in
// its frame. at is the offset where it goes on, and fp where its frame pointer
// points. It's false for what lies there from earlier calls, for variables that
// the call left or didn't get to, and for those that get a new value first.
func (f *Func) Needs(at int, place, fp uint64) bool {
	i, off := f.index(at), int64(place-fp)+f.fp
	if i < 0 || !f.hasFP || f.wild || f.Reenters() || off < f.body || inside(f.inlined, at) ||
		slices.ContainsFunc(f.saved, func(s saved) bool { return off < s.off+8 && s.off < off+8 }) {
		return true
	}
	here := i
	if i > 0 && f.ins[i-1].calls() {
		here--
	}
	var v *variable
	for _, o := range f.vars {
		if !f.begun(o, here) {
			continue
		} else if f.has(o, off) || f.has(o, off+7) {
			v = o
		} else if o.lost && !o.callers {
			return true
		}
	}
	if v != nil && v.text {
		return false
	}
	set, passed, used := false, false, false
	for n, ran := range f.ran(i) {
		a, _ := f.touches(n, off, 8, v)
		if ran {
			set, passed = set || a&(write|addr) != 0, passed || a&addr != 0
		}
		used = used || a&(read|addr) != 0
	}
	if !set {
		return false
	}
	if passed || v == nil && !used { // something may have its address, or it's an argument
		return true
	}
	needs := false
	f.follow(i, 1, true, func(n int, old []bool) {
		a, all := f.touches(n, off, 8, v)
		needs = needs || old[0] && a&(read|addr) != 0
		old[0] = old[0] && !(a == write && all)
	})
	return needs
}

// Keeps reports whether a call may still use what it put into a register that
// others have to give back. at is the offset where it goes on.
func (f *Func) Keeps(at int) bool {
	i, back := f.index(at), []int{rbx, 12, 13, 14, 15}
	if f.arm {
		back = []int{19, 20, 21, 22, 23, 24, 25, 26, 27, 28}
	}
	if i < 0 || f.wild || f.Reenters() {
		return true
	}
	keeps := false
	f.follow(i, len(back), true, func(n int, old []bool) {
		in := &f.ins[n]
		keeps = keeps || in.odd
		for k, r := range back {
			keeps = keeps || old[k] && !in.use.and(gpr(r)).empty()
			old[k] = old[k] && in.def.and(gpr(r)).empty()
		}
	})
	return keeps
}

// Above reports whether a place is above the frame of a call.
func (f *Func) Above(place, fp uint64) bool { return f.hasFP && int64(place-fp)+f.fp >= 0 }

// Called reports whether a call that goes on at an offset can have its return
// address at a place on the stack (x86-64).
func (f *Func) Called(at int, place, fp uint64) bool {
	i := f.index(at) - 1
	return i >= f.setup && !f.arm && f.hasFP && f.ins[i].calls() && f.known[i] && int64(place-fp)+f.fp == f.sp[i]-8
}

// has reports whether a variable has a place. The debug information doesn't
// tell the size of a type that is only declared.
func (f *Func) has(v *variable, off int64) bool {
	if v.lost || v.typ.Size > 0 || off <= v.off {
		return v.holds(off)
	}
	return !slices.ContainsFunc(f.vars, func(o *variable) bool { return o.off > v.off && o.off <= off })
}

// begun reports whether a variable may have a value at an instruction. One
// that is declared further down gets it later, in every round of a loop.
func (f *Func) begun(v *variable, i int) bool {
	at := f.ins[i].off
	r := f.rowAt(at)
	return inside(v.scope, at) && (r < 0 || v.elsewhere || f.rows[r].file != f.rows[0].file || v.line <= f.rows[r].line)
}

// ran returns the instructions that may have run when a call gets to
// instruction at.
func (f *Func) ran(at int) []bool {
	out := make([]bool, len(f.ins))
	home := f.of[at]
	for i := f.blocks[home].from; i < at; i++ {
		out[i] = true
	}
	seen := map[int]bool{}
	for todo := slices.Clone(f.blocks[home].pred); len(todo) > 0; {
		b := todo[0]
		if todo = todo[1:]; seen[b] {
			continue
		}
		seen[b] = true
		todo = append(todo, f.blocks[b].pred...)
		for i := f.blocks[b].from; i < f.blocks[b].to; i++ {
			out[i] = true
		}
	}
	return out
}

// touches returns what an instruction does with some bytes at a place in the
// frame, which belong to v, or else to a temporary value. all means that it
// writes all of them. If it isn't certain where it goes, it may be anything.
func (f *Func) touches(n int, off, size int64, v *variable) (a access, all bool) {
	at, s, ok := f.slot(n)
	if !ok {
		if s = f.ins[n].frame; s == nil || !s.sp || n < f.setup {
			return 0, false
		} else if !f.known[n] {
			return addr, false
		}
		at = f.sp[n] + s.off
	}
	if s.access&addr == 0 && !s.index && s.size > 0 {
		if at >= off+size || off >= at+s.size {
			return 0, false
		}
		return s.access, at <= off && at+s.size >= off+size
	}
	if v != nil {
		if array := v.typ.Size != 8; s.index && array || f.has(v, at) || array && at > v.off && f.has(v, at-1) {
			return addr, false
		}
		return 0, false
	}
	for _, o := range f.vars { // clang gives each its own place, and destroys some outside of their scope
		if (!f.gcc || inside(o.scope, f.ins[n].off)) && (f.has(o, at) || !s.index && at <= off && o.off > at && o.off <= off) {
			return 0, false
		}
	}
	if s.index || at < off+size {
		return addr, false
	}
	return 0, false
}

// spare reports whether a value that the function put into its frame isn't
// needed from instruction at on.
func (f *Func) spare(at int, p place) bool {
	if p.access&addr != 0 || p.index || p.size == 0 || slices.ContainsFunc(f.vars, func(v *variable) bool { return f.has(v, p.off) || f.has(v, p.off+p.size-1) }) {
		return false
	}
	needs := false
	f.follow(at, 1, true, func(n int, old []bool) {
		a, all := f.touches(n, p.off, p.size, nil)
		needs = needs || old[0] && a&(read|addr) != 0
		old[0] = old[0] && !(a == write && all)
	})
	return !needs
}

// isText reports whether a variable is an array of char, which holds no pointers.
func isText(d *dwarf.Data, e *dwarf.Entry) bool {
	if e.Val(dwarf.AttrAlignment) != nil { // maybe room for something else
		return false
	}
	for r, array := d.Reader(), false; ; {
		off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return false
		}
		r.Seek(off)
		var err error
		if e, err = r.Next(); err != nil || e == nil {
			return false
		}
		switch e.Tag {
		case dwarf.TagArrayType:
			array = true
		case dwarf.TagBaseType:
			return array && e.Val(dwarf.AttrName) == "char"
		case dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagTypedef:
		default:
			return false
		}
	}
}
