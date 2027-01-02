package code

import (
	"maps"
	"slices"
)

// Use is a place where a function refers to a variable.
type Use struct {
	At      int  // in the instruction that does
	Pointer bool // that loads the variable's address
	Results int  // how many registers of the function's result may have an address
	Linked  func(from, to int) bool
	GNU     bool                        // gcc made it: it loads what it passes right before the call
	Plain   func() []Local              // the places of variables that are nothing but a pointer
	Pads    func(at int) ([]int, error) // where an exception from a call goes on
}

// Local is a place in a function's frame, from the stack pointer before the call, from
// the frame pointer, or from the stack pointer after the function's start.
type Local struct {
	Frame, Stack bool
	Off          int64
}

// OnlyReads reports whether a function does nothing with the variable there but
// to read it. It reports false where it can't tell.
func OnlyReads(arch string, b []byte, u Use) bool {
	w := walk{Use: u, code: b, arch: arch, decode: x86, seen: map[int][]held{}}
	if arch == "arm64" {
		w.decode = arm64
	}
	for at := 0; at < len(b); {
		in, err := w.decode(b[at:])
		end := at + in.size
		switch {
		case err != nil || in.size == 0:
			return false
		case end <= u.At:
			at = end
			continue
		case in.flow != next || in.mem == store:
			return false
		case u.Pointer:
			return in.mem == load && !in.some && in.n == 8 && len(in.regs) == 1 && in.regs[0] < Vec && w.from(end, held{in.regs[0]: false})
		case in.mem == load:
			return true
		}
		return len(in.writes) == 1 && in.writes[0] < Vec && w.from(end, held{in.writes[0]: false})
	}
	return false
}

// held are the registers with the address, or with one near it, and the places in the
// function's frame, as inFrame names them. It's true for places that can't be an argument
// on the stack, and for a register if that is nothing but left over in it.
type held map[int]bool

const inFrame = 1 << 40

func (h held) has(r int) bool { _, ok := h[r]; return ok }

func (h held) any(rs []int) bool { return slices.ContainsFunc(rs, h.has) }

// places returns the places in the frame that share bytes with a part of it. It reports
// false if one of them is only partly in that.
func (h held) places(at, size int64) (out []int, whole bool) {
	for k := range h {
		if off := int64(k) - inFrame; k > inFrame/2 && off < at+size && at < off+8 {
			if off < at || off+8 > at+size || size != 8 {
				return nil, false
			}
			out = append(out, k)
		}
	}
	return out, true
}

// covers reports whether nothing can go wrong with o that can't with h.
func (h held) covers(o held) bool {
	for k, safe := range o {
		if s, ok := h[k]; !ok || s && !safe {
			return false
		}
	}
	return true
}

// frame says where the stack and frame pointers are, from where the stack began.
type frame struct {
	sp, fp       int64
	hasSP, hasFP bool
}

type walk struct {
	Use
	code   []byte
	arch   string
	decode func([]byte) (insn, error)
	seen   map[int][]held

	frames map[int]frame  // before each instruction
	odd    bool           // it's another one after another way there
	body   *frame         // after the function's start
	moves  bool           // the stack pointer goes somewhere that only the program knows
	taken  []int64        // places in the frame whose addresses the function takes
	sets   map[int]uint64 // before each instruction, the registers that got something since the last jump or call
	begins map[int]int    // for each instruction, the first one since then
	plain  map[int64]bool // where variables are that are nothing but a pointer
	saves  []int          // instructions that lend the stack pointer to a register that is then saved
	lent   map[int]bool   // those, and the ones that get it back
}

func (w *walk) from(at int, h held) bool {
	for len(h) > 0 {
		if at < 0 || at >= len(w.code) || len(w.seen[at]) > 16 {
			return false
		} else if slices.ContainsFunc(w.seen[at], func(o held) bool { return o.covers(h) }) {
			return true
		}
		w.seen[at] = append(w.seen[at], maps.Clone(h))
		in, err := w.decode(w.code[at:])
		if err != nil || in.size == 0 || !w.step(in, at, h) || h.has(w.framePointer()) {
			return false
		}
		if in.flow != next {
			for k := range h {
				if k > inFrame/2 {
					h[k] = true
				}
			}
		}
		end := at + in.size
		switch {
		case in.flow == call:
			if w.calls(h); len(h) == 0 {
				return true
			}
			pads, err := w.Pads(at)
			if err != nil {
				return false
			}
			for _, p := range pads {
				if !w.from(p, maps.Clone(h)) {
					return false
				}
			}
			if end == len(w.code) {
				return true // that never returns
			}
		case in.flow == next || w.leaves(at):
		case in.ret:
			return !h.any(w.results())
		case in.jump == 0:
			return w.traps(at)
		case w.Linked(at, end):
			return false
		default:
			if in.cond && !w.from(end, maps.Clone(h)) {
				return false
			}
			end = at + int(in.jump)
		}
		at = end
	}
	return true
}

// step follows an instruction. It reports false if that does something else with the address.
func (w *walk) step(in insn, at int, h held) bool {
	framed := in.mem != none && in.base < 0 && in.base != noReg
	base := in.mem != none && in.base >= 0 && h.has(in.base)
	others := slices.Clone(in.reads) // but the one that says where
	if i := slices.Index(others, in.at-1); in.some && i >= 0 {
		others = slices.Delete(others, i, i+1)
	}
	gets := h.any(others)
	var got []int
	switch {
	case framed && in.mem != address:
		ok, reads := w.local(in, at, h, &got)
		if gets = gets || reads; !ok {
			return false
		}
	case in.mem == store && (base || h.any(in.reads) || h.any(in.regs)):
		return false
	case in.mem == address:
		gets = base || h.any(in.reads)
	}
	if in.mem == load {
		w.reach(h, in.base)
		w.reach(h, in.at-1)
	}
	if w.GNU {
		for _, r := range in.reads {
			w.reach(h, r)
		}
	}
	if in.flow == call {
		for r := range h {
			if !h[r] && (r < inFrame/2 && w.passed(r, at) || r > inFrame/2 && w.argument(at, int64(r)-inFrame)) {
				return false
			}
		}
		return !h.any(in.reads)
	} else if in.flow == jump && !in.cond && h.any(in.reads) {
		return false
	}
	copied := in.to != noReg && h.has(in.from)
	copies := in.mem == store && in.base == 7 && slices.Equal(in.writes, []int{1, 6, 7}) && h.has(6)
	changed := slices.Concat(in.writes, []int{in.to})
	if in.mem != store {
		changed = append(changed, in.regs...)
	}
	for _, r := range changed {
		if delete(h, r); gets && r >= Vec {
			return false
		} else if gets && slices.Contains(in.writes, r) {
			h[r] = false
		}
	}
	for _, r := range got {
		h[r] = false
	}
	if copies {
		h[6] = false
	}
	if copied {
		if in.to >= Vec || in.n != 8 || in.half > 0 {
			return false
		}
		h[in.to] = false
	}
	return true
}

// reach notes that a register did what the address is in there for.
func (w *walk) reach(h held, r int) {
	if (w.GNU || w.arch == "arm64" && r == 8) && h.has(r) {
		h[r] = true
	}
}

// local follows an instruction that reads or changes the function's frame. got are the
// registers that get the address from there. Or the result of the instruction does.
func (w *walk) local(in insn, at int, h held, got *[]int) (ok, result bool) {
	puts := in.mem == store && h.any(in.regs)
	if in.mem == store && h.any(in.reads) {
		return false, false
	} else if !puts && !slices.ContainsFunc(slices.Collect(maps.Keys(h)), func(k int) bool { return k > inFrame/2 }) {
		return true, false
	}
	where, ok := w.place(in, at)
	if !ok || puts && (in.some || in.n != 8 || !w.keeps(in)) {
		return false, false
	}
	if in.some {
		for k := range h {
			if at := int64(k) - inFrame; k > inFrame/2 && at+8 > where && in.mem == load && !w.plain[at] {
				return false, false
			}
		}
		return true, false
	}
	if len(in.regs) == 0 {
		held, whole := h.places(where, int64(in.n))
		switch {
		case !whole:
			return false, false
		case len(held) == 0:
			return true, false
		case in.mem == store:
			return len(in.writes) == 0, false
		}
		return in.sp == 0, true
	}
	was := maps.Clone(h)
	for i, r := range in.regs {
		place := where + int64(i*in.n)
		held, whole := h.places(place, int64(in.n))
		if !whole {
			return false, false
		}
		for _, k := range held {
			if in.mem == store {
				delete(h, k)
			} else if h[k] = true; r >= Vec {
				return false, false
			} else {
				*got = append(*got, r)
			}
		}
		if in.mem == store && was.has(r) {
			if slices.ContainsFunc(w.taken, func(t int64) bool { return t <= place && !(w.plain[place] && t != place && t > -inFrame/2) }) {
				return false, false // it may be in what begins there
			}
			h[int(inFrame+place)] = false
			w.reach(h, r)
		}
	}
	return true, false
}

// keeps reports whether a store to the frame may be to a variable.
func (w *walk) keeps(in insn) bool { return in.base == fp || w.arch == "arm64" && !in.push }

// argument reports whether a place in the frame may be an argument of a call. They
// are stored right before that, from the stack pointer on.
func (w *walk) argument(at int, where int64) bool {
	f := w.frames[at]
	if !f.hasSP {
		return true
	}
	if w.sets == nil {
		w.fill()
	}
	puts := map[int64]int64{}
	through := noReg // another register with the stack pointer
	for i := w.begins[at]; i < at; {
		in, err := w.decode(w.code[i:])
		if err != nil || in.size == 0 {
			return true
		}
		if r, saved := w.lends(in, i); r != noReg && (len(saved) == 0 || w.lent[i]) {
			through = r
		} else if w.lent[i] {
			through = in.regs[0]
		} else if in.mem == store && (in.base == sp || through != noReg && in.base == through) {
			to, known := f.sp+in.off, true
			if in.base == sp {
				to, known = w.frames[i].place(in)
			}
			if !known {
				return true
			}
			n := int64(in.n)
			for k := range int64(max(len(in.regs), 1)) {
				puts[to+k*n] = max(puts[to+k*n], n)
			}
		}
		i += in.size
	}
	for p := f.sp; p <= where; {
		n, ok := puts[p]
		if !ok && p%8 != 0 {
			p = (p + 7) &^ 7
			continue
		} else if !ok && (p-f.sp)%16 == 8 { // one of 16 bytes may follow
			p += 8
			continue
		} else if !ok {
			return false
		} else if p == where {
			return true
		}
		p += n
	}
	return false
}

// lends returns the register that an instruction copies the stack pointer to, if that
// only stores arguments of the next call, as clang does, and where it is saved.
func (w *walk) lends(in insn, at int) (r int, saved []int) {
	if w.arch != "arm64" || in.mem != address || in.base != sp || in.off != 0 || in.some || len(in.writes) != 1 {
		return noReg, nil
	}
	ok, saved := w.passes(in.writes[0], at+in.size)
	if !ok {
		return noReg, nil
	}
	return in.writes[0], saved
}

// passes reports whether a register only stores arguments of the next call, and which
// instructions save it in the frame.
func (w *walk) passes(r, at int) (ok bool, saved []int) {
	if r < 8 || r > 17 {
		return false, nil
	}
	for at < len(w.code) {
		in, err := w.decode(w.code[at:])
		if err != nil || in.size == 0 || in.at-1 == r || in.from == r {
			return false, nil
		} else if in.mem == store && slices.Contains(in.regs, r) {
			if in.base != sp && in.base != fp || in.some || in.push || in.n != 8 || len(in.regs) != 1 {
				return false, nil
			}
			saved = append(saved, at)
		} else if in.base == r && in.mem != store || in.base != r && slices.Contains(in.reads, r) {
			return false, nil
		} else if in.flow == call {
			return true, saved
		} else if in.flow != next || slices.Contains(in.writes, r) || in.to == r || slices.Contains(in.regs, r) {
			return false, nil
		}
		at += in.size
	}
	return false, nil
}

// settle decides whether the saved copies of the stack pointer are only for arguments too.
// If not, the whole frame is in reach of who gets one.
func (w *walk) settle() {
	lent := map[int]bool{}
	for _, at := range w.saves {
		in, _ := w.decode(w.code[at:])
		_, saved := w.lends(in, at)
		for _, s := range saved {
			if !w.returned(s, w.frames[at], lent) {
				for _, at := range w.saves {
					w.taken = append(w.taken, w.frames[at].sp)
				}
				return
			}
		}
		lent[at] = true
	}
	w.lent = lent
}

// returned reports whether what an instruction saves is only read to store arguments.
func (w *walk) returned(save int, f frame, lent map[int]bool) bool {
	in, _ := w.decode(w.code[save:])
	to, ok := w.frames[save].place(in)
	if !ok || !f.hasSP || slices.ContainsFunc(w.taken, func(t int64) bool { return t <= to }) {
		return false
	}
	for at := 0; at < len(w.code); at += in.size {
		if in, _ = w.decode(w.code[at:]); in.mem == none || in.mem == address || in.base != sp && in.base != fp {
			continue
		}
		from, ok := w.frames[at].place(in)
		if !ok || in.some {
			return false
		} else if from >= to+8 || from+int64(in.n*max(len(in.regs), 1)) <= to || at == save {
			continue
		}
		if in.mem == store || from != to || in.n != 8 || len(in.regs) != 1 || w.frames[at].sp != f.sp {
			return false
		}
		if ok, saved := w.passes(in.regs[0], at+in.size); !ok || len(saved) > 0 {
			return false
		}
		lent[at] = true
	}
	return true
}

// place returns where a memory operand in the frame is.
func (w *walk) place(in insn, at int) (int64, bool) {
	if w.frames == nil {
		w.survey()
	}
	f, ok := w.frames[at]
	if w.odd || !ok {
		return 0, false
	}
	return f.place(in)
}

func (f frame) place(in insn) (int64, bool) {
	if in.base == fp {
		return f.fp + in.off, f.hasFP
	} else if in.push {
		f.sp += in.sp
	}
	return f.sp + in.off, f.hasSP
}

// survey finds out where the frame is at each instruction, and what has its address.
func (w *walk) survey() {
	w.frames = map[int]frame{}
	w.lay(0, frame{hasSP: true})
	var f frame // where exceptions and tables lead to
	if w.body != nil {
		f = *w.body
		f.hasSP = f.hasSP && !w.moves
	}
	w.plain = map[int64]bool{}
	for _, l := range w.Plain() {
		switch {
		case l.Frame && f.hasFP:
			w.plain[f.fp+l.Off] = true
		case l.Stack && f.hasSP:
			w.plain[f.sp+l.Off] = true
		case !l.Frame && !l.Stack && w.arch == "arm64":
			w.plain[l.Off] = true
		case !l.Frame && !l.Stack:
			w.plain[l.Off+8] = true // the return address comes after it
		}
	}
	for at := 0; at < len(w.code); {
		if _, ok := w.frames[at]; !ok {
			w.lay(at, f)
		}
		in, err := w.decode(w.code[at:])
		if err != nil || in.size == 0 {
			w.odd = true
			return
		}
		at += in.size
	}
	w.settle()
}

// lay follows all ways from a place in the code.
func (w *walk) lay(at int, f frame) {
	for at >= 0 && at < len(w.code) {
		if was, ok := w.frames[at]; ok {
			w.odd = w.odd || was != f
			return
		}
		w.frames[at] = f
		in, err := w.decode(w.code[at:])
		if err != nil || in.size == 0 {
			w.odd = true
			return
		}
		w.uses(in, at, f)
		if in.push {
			f.sp += in.sp
		}
		if in.frame {
			f.fp, f.hasFP = f.sp+in.off, f.hasSP
		} else if r := w.framePointer(); slices.Contains(in.writes, r) || in.to == r || in.mem == load && slices.Contains(in.regs, r) {
			f.fp, f.hasFP = 0, false
		}
		if !in.push {
			f.sp += in.sp
		}
		if in.lost || in.by > 0 || !f.hasSP {
			w.moves = w.moves || f.hasSP
			f.sp, f.hasSP = 0, false
		}
		end := at + in.size
		if in.flow != next && w.body == nil {
			b := w.frames[at]
			w.body = &b
		}
		switch {
		case w.leaves(at):
			f = frame{}
		case in.flow != jump:
		case in.ret || in.jump == 0:
			return
		default:
			if in.cond {
				w.lay(end, f)
			}
			end = at + int(in.jump)
		}
		at = end
	}
}

// uses notes what an instruction says about the frame.
func (w *walk) uses(in insn, at int, f frame) {
	framed := in.base == sp || in.base == fp
	where, known := f.place(in)
	pointers := []int{w.framePointer()}
	if w.arch != "arm64" {
		pointers = append(pointers, 4)
	}
	if !f.hasFP {
		pointers = pointers[1:] // it has something else
	}
	reads := slices.Concat(in.reads, []int{in.from})
	if in.mem == store {
		reads = append(reads, in.regs...)
	}
	lent, saved := w.lends(in, at)
	switch {
	case lent != noReg && len(saved) == 0:
	case lent != noReg:
		w.saves = append(w.saves, at)
	case in.mem == address && framed && known && !in.lost:
		w.taken = append(w.taken, where)
	case in.mem == address && framed && !in.lost, w.arch == "arm64" && w.adds(at), slices.ContainsFunc(pointers, func(r int) bool { return slices.Contains(reads, r) }):
		w.taken = append(w.taken, -inFrame/2)
	}
}

// adds reports whether an instruction puts the stack pointer and a register into another one.
func (w *walk) adds(at int) bool {
	i := le.Uint32(w.code[at:])
	return i&0x1f200000 == 0x0b200000 && i>>5&31 == 31 && i&31 != 31
}

func (w *walk) framePointer() int {
	if w.arch == "arm64" {
		return 29
	}
	return 5
}

func (w *walk) results() []int {
	if w.arch == "arm64" {
		return []int{0, 1}[:w.Results]
	}
	return []int{0, 2}[:w.Results]
}

// leaves reports whether an instruction is leave, which goes on with the next one.
func (w *walk) leaves(at int) bool { return w.arch != "arm64" && w.code[at] == 0xc9 }

// passed reports whether a register may hold an argument of a call. They are filled from the
// first one on.
func (w *walk) passed(r, at int) bool {
	order := []int{7, 6, 2, 1, 8, 9}
	if w.arch == "arm64" {
		if order = []int{0, 1, 2, 3, 4, 5, 6, 7}; r == 8 { // where a large result goes
			return true
		}
	}
	if w.sets == nil {
		w.fill()
	}
	i := slices.Index(order, r)
	if i > 0 && i%2 == 0 {
		order = slices.Delete(order, i-1, i) // it may be left out before a number of 16 bytes
		i--
	}
	return i >= 0 && !slices.ContainsFunc(order[:i], func(r int) bool { return w.sets[at]>>r&1 == 0 })
}

func (w *walk) fill() {
	w.sets, w.begins = map[int]uint64{}, map[int]int{}
	set, begin := uint64(0), 0
	for at := 0; at < len(w.code); {
		w.sets[at], w.begins[at] = set, begin
		in, err := w.decode(w.code[at:])
		if err != nil || in.size == 0 {
			set = ^uint64(0)
			at++
			continue
		}
		changed := slices.Concat(in.writes, []int{in.to})
		if in.mem == load {
			changed = append(changed, in.regs...)
		}
		for _, r := range changed {
			if r >= 0 {
				set |= 1 << r
			}
		}
		at += in.size
		if in.flow != next {
			set, begin = 0, at
		}
	}
}

// calls forgets what a function doesn't keep.
func (w *walk) calls(h held) {
	kept := []int{3, 12, 13, 14, 15}
	if w.arch == "arm64" {
		kept = []int{19, 20, 21, 22, 23, 24, 25, 26, 27, 28}
	}
	maps.DeleteFunc(h, func(r int, _ bool) bool { return !slices.Contains(kept, r) && r < inFrame/2 })
}

// traps reports whether the program ends at an instruction that goes nowhere.
func (w *walk) traps(at int) bool {
	b := w.code[at:]
	if w.arch == "arm64" {
		return b[3] == 0xd4
	}
	return b[0] == 0xcc || b[0] == 0xf4 || len(b) > 1 && b[0] == 0x0f && b[1] == 0x0b
}
