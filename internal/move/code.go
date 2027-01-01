package move

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Func is a compiled function: its code, and what the debug information says
// about it.
type Func struct {
	Name string
	Code []byte

	arm  bool
	gcc  bool
	mach bool // for a Mac
	gnu  bool // from gcc for Linux on arm64
	ins  []ins
	rows []row
	vars []*variable

	lines map[int]string // all that begin at an offset, also inside a statement

	inlined []span // code of other functions

	refs map[uint64]string // what it refers to, by offset; nil for the program's own code
	pads []obj.Pad         // unknown for that, too
	addr uint64            // where the program has the code
	data func(int) []byte  // what the program has at an offset from the code, or nil
	wild bool              // it has a jump, and hotcraft doesn't know where to

	setup  int     // how many instructions set up the frame
	guard  *slot   // the stack protector's place, or nil
	bySP   bool    // on x86-64: its variables are found from the stack pointer
	checks []bool  // instructions that end the program if it changed
	saved  []saved // registers that it gives back at its end
	fp     int64   // where the frame pointer points
	hasFP  bool    // whether it has one
	body   int64   // where the stack pointer is between two statements
	sp     []int64 // and before each instruction
	known  []bool  // whether that is known
	moved  []shift // how its frame was arranged, or nil
	blocks []block
	of     []int // block of each instruction
	order  []int // blocks, callers of the dominator tree first
	idom   []int
}

// Places in a frame are counted from the stack pointer of the caller before
// the call. On x86-64, the return address is at -8.

type saved struct {
	reg int
	off int64
}

// shift moves a part of a frame.
type shift struct{ from, to, by int64 }

// row is a piece of the line table where a statement begins.
type row struct {
	off  int
	file string
	line int
}

type block struct {
	from, to   int // instructions
	succ, pred []int
	pad        int // the one of succ that handles an exception of the last instruction, or -1
}

func (f *Func) index(off int) int {
	i, ok := slices.BinarySearchFunc(f.ins, off, func(a ins, off int) int { return a.off - off })
	if !ok {
		return -1
	}
	return i
}

// rowAt returns the row that an offset is in, or -1.
func (f *Func) rowAt(off int) int {
	return sort.Search(len(f.rows), func(i int) bool { return f.rows[i].off > off }) - 1
}

// span returns the instructions of a row.
func (f *Func) span(r int) (from, to int) {
	at := func(off int) int {
		return sort.Search(len(f.ins), func(i int) bool { return f.ins[i].off >= off })
	}
	from, to = at(f.rows[r].off), len(f.ins)
	if r+1 < len(f.rows) {
		to = at(f.rows[r+1].off)
	}
	return from, to
}

var errUnknown = errors.New("it has instructions that hotcraft doesn't know")

// analyse fills in everything that follows from the code.
func (f *Func) analyse() error {
	decode := decodeX86
	if f.arm {
		decode = decodeArm64
	}
	for off := 0; off < len(f.Code); {
		in, err := decode(f.Code, off)
		if err != nil {
			return fmt.Errorf("%w at %d % x", errUnknown, off, f.Code[off:min(off+12, len(f.Code))])
		}
		if f.gnu {
			f.join(&in)
		}
		f.ins = append(f.ins, in)
		off = in.end()
	}
	if len(f.ins) == 0 {
		return errors.New("it has no code")
	}
	if f.arm {
		f.prologueArm64()
	} else if err := f.prologueX86(); err != nil {
		return err
	}
	if err := f.graph(); err != nil {
		return err
	}
	if err := f.stack(); err != nil {
		return err
	}
	return f.usesSP()
}

func (f *Func) is(i int, code ...byte) bool {
	return i < len(f.ins) && bytes.Equal(f.Code[f.ins[i].off:f.ins[i].end()], code)
}

var (
	errFrame = errors.New("its stack frame has an unusual form")
	errSize  = errors.New("its stack frame changes its size: alloca, an array of variable size, or a large alignment")
)

func (f *Func) prologueX86() error {
	i := 0
	if f.is(i, 0xf3, 0x0f, 0x1e, 0xfa) { // endbr64
		i++
	}
	if !f.is(i, 0x55) || !f.is(i+1, 0x48, 0x89, 0xe5) { // push rbp; mov rbp, rsp
		return errFrame
	}
	f.fp, f.hasFP, f.body = -16, true, -16
	for i += 2; i < len(f.ins) && f.ins[i].push > 0; i++ {
		r := f.ins[i].push - 1
		if r != rbx && r != r10 && r < 12 {
			break
		}
		f.body -= 8
		f.saved = append(f.saved, saved{r, f.body})
	}
	// A large frame is touched page by page:
	// lea r11, [rsp-N]; 1: sub rsp, 4096; or qword [rsp], 0; cmp rsp, r11; jne 1b
	if i+4 < len(f.ins) && bytes.HasPrefix(f.Code[f.ins[i].off:], []byte{0x4c, 0x8d, 0x9c, 0x24}) && f.ins[i+4].flow == branch && f.ins[i+4].to == f.ins[i+1].off {
		f.body += f.ins[i].frame.off
		i += 5
	}
	for ; i < len(f.ins); i++ {
		switch in := &f.ins[i]; {
		case in.key == "frame" && in.sp < 0:
			f.body += in.sp
			continue
		case f.is(i, 0x48, 0x83, 0x0c, 0x24, 0): // or qword [rsp], 0
			continue
		}
		break
	}
	f.setup = i
	// gcc has the parameters stored first.
	for n := i; n < min(i+24, len(f.ins)-1) && f.ins[n].flow == next; n++ {
		if s := f.ins[n+1].frame; f.ins[n].guard && s != nil && s.access == write {
			f.guard = s
		}
	}
	// A jump over a call, or over a jump to one.
	f.checks = make([]bool, len(f.ins))
	for n := i; f.guard != nil && n < len(f.ins)-2; n++ {
		if f.ins[n].guard && f.ins[n+1].flow == branch {
			f.checks[n+1], f.checks[n+2] = true, true
			if t := f.index(f.ins[n+2].to); t >= 0 && f.ins[n+2].flow == jump {
				f.checks[t] = true
			}
		}
	}
	return nil
}

func (f *Func) prologueArm64() {
	at := int64(0)
	i := 0
loop:
	for ; i < len(f.ins); i++ {
		in := &f.ins[i]
		w := le.Uint32(f.Code[in.off:])
		s := in.frame
		switch {
		case w>>12 == 0xd5032: // bti, paciasp
		case s != nil && s.sp && s.access == write && !in.loose && (!f.hasFP || f.gnu && w&31 != 31):
			rt, rt2 := int(w&31), int(w>>10&31)
			pair, vec := w>>27&7 == 5, w>>26&1 == 1
			if in.sp < 0 && s.off == in.sp {
				at += in.sp
				s = &slot{sp: true, size: s.size}
			}
			regs := []int{rt}
			if pair {
				regs = append(regs, rt2)
			}
			for n, r := range regs {
				if vec && (r < 8 || r > 15) || !vec && (r < 19 || r > 30 || f.hasFP && r > 28) {
					break loop
				}
				if vec {
					r += 64
				}
				f.saved = append(f.saved, saved{r, at + s.off + int64(n)*s.size/int64(len(regs))})
			}
		case strings.HasPrefix(in.key, "frame") && in.sp < 0:
			at += in.sp
		case s != nil && s.sp && s.access == addr && in.def == gpr(x29):
			f.fp, f.hasFP = at+s.off, true
		case w&^(0xfff<<10) == 0xf90003ff && f.hasFP: // str xzr, [sp, #n]: touches a large frame
		default:
			break loop
		}
	}
	f.setup, f.body = i, at
	if f.gnu {
		f.guards()
	}
}

// guards finds what gcc adds on arm64 to check the frame.
func (f *Func) guards() {
	word := func(i int) uint32 { return le.Uint32(f.Code[f.ins[i].off:]) }
	got := func(i int, reg uint32) bool { // adrp and ldr or add
		return i >= f.setup && word(i)&0x9f00001f == 0x90000000|reg &&
			(word(i+1)&0xffc003ff == 0xf9400000|reg<<5|reg || word(i+1)&0xffc003ff == 0x91000000|reg<<5|reg)
	}
	for i := f.setup; i < min(f.setup+24, len(f.ins)-2) && f.ins[i].flow == next; i++ {
		load, s := word(i), f.ins[i+1].frame
		r := load & 31
		if load&0xfffffc00 != 0xf9400000 || s == nil || s.access != write || s.size != 8 || word(i+1)&31 != r || word(i+2) != 0xd2800000|r || !got(i-2, load>>5&31) {
			continue
		}
		f.guard = s
		for n := i - 2; n <= i+2; n++ {
			f.ins[n].guard = true
		}
		break
	}
	if f.guard == nil {
		return
	}
	f.checks = make([]bool, len(f.ins))
	for i := f.setup; i < len(f.ins)-5; i++ {
		s, load := f.ins[i].frame, word(i+1)
		a, b := word(i)&31, load&31
		if s == nil || s.access != read || s.size != 8 || s.sp != f.guard.sp || s.off != f.guard.off ||
			load&0xfffffc00 != 0xf9400000 || word(i+2) != 0xeb000000|b<<16|a<<5|a || word(i+3) != 0xd2800000|b ||
			f.ins[i+4].flow != branch || !got(i-2, load>>5&31) {
			continue
		}
		fail := i + 5 // the call, or a jump to it
		if f.ins[fail].flow == jump {
			fail = f.index(f.ins[fail].to)
		}
		if fail < 0 || f.ins[fail].flow != call {
			continue
		}
		for n := i - 2; n <= i+5; n++ {
			f.checks[n] = true
		}
		f.checks[fail] = true
		// The value that the function returns is in another register meanwhile.
		if i-3 >= f.setup && i+6 < len(f.ins) {
			before, after := word(i-3), word(i+6)
			if before&^(31<<16|31|1<<31) == 0x2a0003e0 && after == before&^(31<<16|31)|before&31<<16|before>>16&31 {
				f.checks[i-3], f.checks[i+6] = true, true
			}
		}
	}
}

// graph finds the blocks of the function and how they follow each other. If
// nothing is known to lead to a block, any call may: it handles exceptions, or
// is the target of a computed jump.
func (f *Func) graph() error {
	lead := make([]bool, len(f.ins)+1)
	lead[0] = true
	pads := make([]int, len(f.ins))
	for i := range f.ins {
		in := &f.ins[i]
		if in.flow == call && f.ends(i) {
			in.flow, in.throws = stop, true
		}
		if in.flow == jump || in.flow == branch {
			switch t := f.index(in.to); {
			case t >= 0:
				lead[t] = true
			case in.to >= 0 && in.to < len(f.Code):
				return errUnknown // into the middle of an instruction
			}
		}
		if in.flow == computed {
			to := f.cases(i)
			f.wild = f.wild || len(to) == 0
			for _, t := range to {
				lead[t] = true
			}
		}
		if in.flow != next && in.flow != call {
			lead[i+1] = true
		}
		pads[i] = -1
		for _, p := range f.pads {
			if in.calls() && uint64(in.off) >= p.From && uint64(in.off) < p.To {
				if pads[i] = f.index(int(p.At)); pads[i] < 0 {
					return errUnknown
				}
				lead[pads[i]], lead[i+1] = true, true
			}
		}
	}
	f.of = make([]int, len(f.ins))
	for i := range f.ins {
		if lead[i] {
			f.blocks = append(f.blocks, block{from: i, pad: -1})
		}
		n := len(f.blocks) - 1
		f.blocks[n].to = i + 1
		f.of[i] = n
	}
	link := func(a, b int) {
		if !slices.Contains(f.blocks[a].succ, b) {
			f.blocks[a].succ = append(f.blocks[a].succ, b)
			f.blocks[b].pred = append(f.blocks[b].pred, a)
		}
	}
	n := len(f.blocks)
	for b := range n {
		i := f.blocks[b].to - 1
		last := &f.ins[i]
		if last.flow == jump || last.flow == branch {
			if t := f.index(last.to); t >= 0 {
				link(b, f.of[t])
			}
		}
		if last.flow == computed {
			for _, t := range f.cases(i) {
				link(b, f.of[t])
			}
		}
		if (last.flow == next || last.flow == call || last.flow == branch) && b+1 < n {
			link(b, b+1)
		}
		if pads[i] >= 0 {
			f.blocks[b].pad = f.of[pads[i]]
			link(b, f.blocks[b].pad)
		}
	}
	seen := make([]bool, n+1)
	visit := func(b int) {
		for stack := []int{b}; len(stack) > 0; {
			b := stack[len(stack)-1]
			if stack = stack[:len(stack)-1]; !seen[b] {
				seen[b] = true
				stack = append(stack, f.blocks[b].succ...)
			}
		}
	}
	visit(0)
	if !slices.Contains(seen[:n], false) {
		f.dominators()
		return nil
	}
	f.blocks = append(f.blocks, block{from: len(f.ins), to: len(f.ins), pad: -1})
	for b := range n {
		if slices.ContainsFunc(f.ins[f.blocks[b].from:f.blocks[b].to], func(in ins) bool { return in.calls() || in.flow == computed }) {
			link(b, n)
		}
	}
	for b := range n {
		if !seen[b] {
			link(n, b)
			visit(b)
		}
	}
	f.dominators()
	return nil
}

// cases returns where a jump through a table goes: in programs, that of a switch
// has offsets, from its start on x86-64. It may return more than that.
func (f *Func) cases(i int) (to []int) {
	if f.data == nil {
		return nil
	}
	if f.arm {
		return f.casesArm64(i)
	}
	for n := i - 1; n >= max(i-8, 0) && f.ins[n].flow == next; n-- {
		in := &f.ins[n]
		if c := f.Code[in.off:in.end()]; len(c) == 7 && c[0]&0xfb == 0x48 && c[1] == 0x8d && c[2]&0xc7 == 5 { // lea reg, [rip+n]
			table := in.end() + int(int32(le.Uint32(c[3:])))
			for b := f.data(table); len(b) >= 4; b = b[4:] {
				t := f.index(table + int(int32(le.Uint32(b))))
				if t < 0 {
					return to
				}
				to = append(to, t)
			}
			return nil
		}
	}
	return nil
}

// casesArm64 knows the code of gcc and clang: adrp and add find the table, adr
// finds what its offsets count from, and gcc's are numbers of instructions.
func (f *Func) casesArm64(i int) (to []int) {
	table, base, scale := -1, -1, 0
	for n := i - 1; n > max(i-8, 0) && f.ins[n].flow == next; n-- {
		in := &f.ins[n]
		w := le.Uint32(f.Code[in.off:])
		far := int(sext(w>>5, 19)<<2 | int64(w>>29&3))
		switch {
		case w&0xffe0fc00 == 0x8b20c800: // add x, x, w, sxtw #2
			scale = 4
		case w&0xffe0fc00 == 0x8b000000: // add x, x, x
			scale = 1
		case w&0x9f000000 == 0x10000000:
			base = in.off + far
		case w&0x9f000000 == 0x90000000:
			next := le.Uint32(f.Code[in.end():])
			if r := w & 31; next&0xffc003ff == 0x91000000|r<<5|r {
				table = int(int64((f.addr+uint64(in.off))&^0xfff) + int64(far)<<12 + int64(next>>10&0xfff) - int64(f.addr))
			}
		}
		if table >= 0 {
			break
		}
	}
	if table < 0 || base < 0 || scale == 0 {
		return nil
	}
	for b := f.data(table); len(b) >= 4; b = b[4:] {
		t := f.index(base + int(int32(le.Uint32(b)))*scale)
		if t < 0 {
			return to
		}
		to = append(to, t)
	}
	return nil
}

// anywhere returns the block that stands for all unknown ways, or -1.
func (f *Func) anywhere() int {
	if n := len(f.blocks) - 1; f.blocks[n].from == len(f.ins) {
		return n
	}
	return -1
}

func (f *Func) dominators() {
	seen := make([]bool, len(f.blocks))
	var post []int
	type step struct{ b, next int }
	seen[0] = true
	for stack := []step{{0, 0}}; len(stack) > 0; {
		s := &stack[len(stack)-1]
		if succ := f.blocks[s.b].succ; s.next < len(succ) {
			c := succ[s.next]
			if s.next++; !seen[c] {
				seen[c] = true
				stack = append(stack, step{c, 0})
			}
			continue
		}
		post = append(post, s.b)
		stack = stack[:len(stack)-1]
	}
	slices.Reverse(post)
	f.order = post
	rank := make([]int, len(f.blocks))
	f.idom = make([]int, len(f.blocks))
	for i := range f.idom {
		f.idom[i] = -1
	}
	for i, b := range post {
		rank[b] = i
	}
	f.idom[0] = 0
	for again := true; again; {
		again = false
		for _, b := range post[1:] {
			best := -1
			for _, p := range f.blocks[b].pred {
				if f.idom[p] < 0 {
					continue
				}
				for q := p; best >= 0 && best != q; {
					if rank[best] > rank[q] {
						best = f.idom[best]
					} else {
						q = f.idom[q]
					}
				}
				if best < 0 {
					best = p
				}
			}
			if best >= 0 && f.idom[b] != best {
				f.idom[b], again = best, true
			}
		}
	}
}

// dominates reports whether every way to block b goes through a.
func (f *Func) dominates(a, b int) bool {
	for f.idom[b] >= 0 {
		if a == b {
			return true
		}
		if b == 0 {
			return false
		}
		b = f.idom[b]
	}
	return false
}

// back reports whether going from a to b begins a loop's next round.
func (f *Func) back(a, b int) bool { return f.dominates(b, a) }

type loop struct {
	head   int
	ends   []int // blocks that lead back to the head
	blocks map[int]bool
}

// loops returns the loops, outer ones before those inside.
func (f *Func) loops() []*loop {
	var out []*loop
	at := map[int]*loop{}
	for _, b := range f.order {
		for _, s := range f.blocks[b].succ {
			if !f.back(b, s) {
				continue
			}
			l := at[s]
			if l == nil {
				l = &loop{head: s, blocks: map[int]bool{s: true}}
				at[s] = l
				out = append(out, l)
			}
			l.ends = append(l.ends, b)
			for todo := []int{b}; len(todo) > 0; {
				c := todo[0]
				if todo = todo[1:]; !l.blocks[c] {
					l.blocks[c] = true
					todo = append(todo, f.blocks[c].pred...)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b *loop) int { return len(b.blocks) - len(a.blocks) })
	return out
}

// before returns the instructions that may have run when a call of the
// function gets to instruction at for the first time in a round of its loops.
func (f *Func) before(at int) []bool {
	out := make([]bool, len(f.ins))
	home := f.of[at]
	for i := f.blocks[home].from; i < at; i++ {
		out[i] = true
	}
	seen := map[int]bool{home: true}
	for todo := []int{home}; len(todo) > 0; {
		b := todo[0]
		todo = todo[1:]
		for _, p := range f.blocks[b].pred {
			if seen[p] || f.back(p, b) {
				continue
			}
			seen[p] = true
			todo = append(todo, p)
			for i := f.blocks[p].from; i < f.blocks[p].to; i++ {
				out[i] = true
			}
		}
	}
	return out
}

// after returns the instructions that may run from instruction at on.
func (f *Func) after(at int) []bool {
	out := make([]bool, len(f.ins))
	home := f.of[at]
	for i := at; i < f.blocks[home].to; i++ {
		out[i] = true
	}
	seen := map[int]bool{}
	for todo := slices.Clone(f.blocks[home].succ); len(todo) > 0; {
		b := todo[0]
		if todo = todo[1:]; seen[b] {
			continue
		}
		seen[b] = true
		todo = append(todo, f.blocks[b].succ...)
		for i := f.blocks[b].from; i < f.blocks[b].to; i++ {
			out[i] = true
		}
	}
	return out
}

// stack follows the stack pointer through the function.
func (f *Func) stack() error {
	f.sp, f.known = make([]int64, len(f.ins)), make([]bool, len(f.ins))
	in := make([]int64, len(f.blocks))
	have := make([]bool, len(f.blocks))
	wild := f.anywhere()
	for _, b := range f.order {
		at, ok := in[b], have[b]
		if b == wild || slices.ContainsFunc(f.blocks[b].pred, func(p int) bool { return p == wild || f.blocks[p].pad == b }) {
			at, ok = f.body, true // the unwinder puts it there
		}
		for i := f.blocks[b].from; i < f.blocks[b].to; i++ {
			if i < f.setup {
				continue
			}
			if i == f.setup {
				at, ok = f.body, true
			}
			f.sp[i], f.known[i] = at, ok
			switch n := &f.ins[i]; {
			case n.spSet:
				if !f.leaves(i) {
					return errSize
				}
				ok = false
			default:
				at += n.sp
			}
		}
		for _, s := range f.blocks[b].succ {
			if ok && !have[s] {
				in[s], have[s] = at, true
			} else if ok && in[s] != at && s != wild && s != f.blocks[b].pad {
				return errSize
			}
		}
	}
	return nil
}

// usesSP finds out whether the variables are found from the stack pointer. gcc
// does that if it once thought of aligning the frame for AVX registers.
func (f *Func) usesSP() error {
	if f.arm {
		return nil
	}
	other := false
	for i := f.setup; i < len(f.ins); i++ {
		other = other || f.ins[i].spGet
		switch s := f.ins[i].frame; {
		case s == nil, !s.sp && slices.ContainsFunc(f.saved, func(r saved) bool { return r.off == f.fp+s.off }):
		case !s.sp && s.off < 0 && !f.ins[i].spSet:
			f.bySP = false
			return nil
		case s.sp && (s.access&(read|addr) != 0 || s == f.guard):
			f.bySP = true
		}
	}
	if f.bySP && other {
		return errFrame
	}
	return nil
}

// leaves reports whether an instruction that sets the stack pointer belongs
// to the function's end.
func (f *Func) leaves(i int) bool {
	if !f.arm && f.is(i, 0xc9) { // leave
		return true
	}
	for ; i < len(f.ins); i++ {
		switch f.ins[i].flow {
		case ret:
			return true
		case next:
		default:
			return false
		}
	}
	return false
}

// slot returns the place in the frame that an instruction refers to.
func (f *Func) slot(i int) (off int64, s *slot, ok bool) {
	s = f.ins[i].frame
	if s == nil || i < f.setup {
		return 0, nil, false
	}
	switch {
	case !s.sp && f.hasFP:
		return f.fp + s.off, s, true
	case s.sp && (f.arm || f.bySP) && f.known[i]:
		return f.sp[i] + s.off, s, true
	}
	return 0, nil, false
}

// lowest returns the end of the frame.
func (f *Func) lowest() int64 {
	low := f.body
	for i := range f.ins {
		if off, _, ok := f.slot(i); ok {
			low = min(low, off)
		}
	}
	return low
}

// free reports whether the code from instruction at on needs a register that
// it doesn't set first. Between two statements, it never does.
func (f *Func) free(at int) (regs, error) {
	all := regs{g: 1<<32 - 1 | flags, v: 1<<63 | 0xffffffff}
	keep := gpr(rsp).or(gpr(rbp))
	if f.arm {
		keep = gpr(sp64).or(gpr(x29)).or(gpr(x30)).or(gpr(18))
	}
	all = all.minus(keep)
	unset := make([]regs, len(f.blocks))
	home := f.of[at]
	var calls regs // unset at one of the calls
	run := func(i, to int, u regs) (regs, regs, error) {
		calls = regs{}
		for ; i < to && !u.empty(); i++ {
			n := &f.ins[i]
			if n.odd {
				return u, regs{}, errUnknown
			}
			if need := n.use.and(u); !need.empty() {
				return u, need, nil
			}
			if u = u.minus(n.def); n.calls() {
				calls = calls.or(u)
			}
		}
		return u, regs{}, nil
	}
	todo := []int{}
	send := func(b int, out regs) {
		for _, s := range f.blocks[b].succ {
			u := out
			if s == f.anywhere() {
				u = calls
			}
			if more := u.minus(unset[s]); !more.empty() {
				unset[s] = unset[s].or(u)
				todo = append(todo, s)
			}
		}
	}
	u, need, err := run(at, f.blocks[home].to, all)
	if err != nil || !need.empty() {
		return need, err
	}
	send(home, u)
	for len(todo) > 0 {
		b := todo[0]
		todo = todo[1:]
		u, need, err := run(f.blocks[b].from, f.blocks[b].to, unset[b])
		if err != nil || !need.empty() {
			return need, err
		}
		send(b, u)
	}
	return regs{}, nil
}
