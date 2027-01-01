// Package code reads the machine code of unoptimised functions, as far as it
// takes to call one again: where it keeps its arguments, and whether they are
// still there.
package code

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
)

var le = binary.LittleEndian

// Vec is the number of the first vector register. The others have the number
// that the CPU gives them.
const Vec = 32

// Slot is a place in a function's frame.
type Slot struct {
	Off  int64 // from the stack pointer at the function's start
	Size int
}

// Func is what the code of a function says about its arguments.
type Func struct {
	Used  map[int]int  // the registers that hold arguments, and how many bytes it uses
	Saved map[int]Slot // where their values stay during the whole call
	End   uint64       // where the code begins that comes after saving them

	Stack      int64 // how many bytes of arguments it reads that are on the stack
	StackDirty bool  // it may change those

	Writes  bool // it may change memory outside its frame
	Aligned bool // it may rely on where the stack begins: it calls something, or moves 16 bytes at once
	Loose   bool // it calls something without aligning the stack
}

type memory int

const (
	none memory = iota
	load
	store
	address // it takes the address, and may do anything with it later
)

type flow int

const (
	next flow = iota
	jump
	call
)

const (
	noReg = -1
	sp    = -2
	fp    = -3
)

// insn is the part of an instruction that matters here.
type insn struct {
	size   int
	reads  []int
	writes []int

	mem  memory
	base int // sp, fp, another register, or noReg
	off  int64
	some bool  // it's somewhere in an array that begins there
	at   int   // the register that says where + 1
	n    int   // how many bytes of memory, or of a register that is copied
	regs []int // what a plain load or store moves, n bytes each

	from, to int // a copy between registers, or noReg
	half     int // it only sets the lower half of to, if 1, or the upper one, if 2

	set   int64 // the value that a register gets, if known
	known bool
	part  uint32 // it only sets 16 bits, and this is their place + 1

	push  bool  // a store at a new stack pointer
	sp    int64 // added to the stack pointer
	by    int   // the register that is added to it + 1
	down  bool  // or subtracted
	lost  bool  // the stack pointer can't be followed any more
	frame bool  // the frame pointer becomes the stack pointer + off
	upper bool  // it clears all vector registers but their first 16 bytes
	flow  flow
	jump  int64 // how far a jump to a fixed place goes, from the instruction's start
	cond  bool  // a jump that may not happen
	ret   bool
}

type value struct{ reg, size int }

type reader struct {
	fn        *Func
	regs      map[int]value // which argument a register still holds
	upper     map[int]value // the same for its upper 4 bytes, if they have another one
	sums      map[int]int64 // the values of registers
	slots     map[int64]value
	dirty     []Slot
	addrs     map[int]int64 // the places that registers point to
	taken     []int64       // places that something else may change
	only      Reads
	sp, fp    int64
	body      int64 // the stack pointer after the function's start
	hasSP     bool
	hasFP     bool
	params    []int // registers that can hold arguments
	scratch   []int // registers that a call may change, but doesn't get
	results   []int // of a call
	kept      []int // that a call doesn't change
	first     bool  // still in the code before the first jump or call
	stale     map[int]bool
	own       map[int]bool            // registers that the function has written on every way here
	later     map[uint64]map[int]bool // the same for the ways that jump to a place
	ended     bool                    // the instruction before never goes on to this one
	stackArgs int64                   // where arguments on the stack begin
}

// Reads reports whether the call that returns to an offset only reads what the
// argument in a register points to. The first of those registers may be this.
type Reads func(ret uint64, this bool) bool

// Read reads the code of a whole function.
func Read(arch string, code []byte, only Reads) (*Func, error) {
	r := &reader{
		fn:   &Func{Used: map[int]int{}, Saved: map[int]Slot{}},
		regs: map[int]value{}, upper: map[int]value{}, sums: map[int]int64{}, slots: map[int64]value{}, stale: map[int]bool{}, addrs: map[int]int64{}, own: map[int]bool{}, later: map[uint64]map[int]bool{}, only: only, hasSP: true, first: true,
	}
	var decode func([]byte) (insn, error)
	switch arch {
	case "amd64":
		decode = x86
		r.params = []int{7, 0, 1, 2, 6, 8, 9, 10} // rax counts the vector registers of a variadic call
		r.scratch = []int{0, 10, 11}
		r.results = []int{0, 2, Vec, Vec + 1}
		r.kept = []int{3, 12, 13, 14, 15}
		r.stackArgs = 8
	case "arm64":
		decode = arm64
		r.params = []int{0, 1, 2, 3, 4, 5, 6, 7, 8}
		r.scratch = []int{9, 10, 11, 12, 13, 14, 15, 16, 17, 18}
		r.results = []int{0, 1, Vec, Vec + 1, Vec + 2, Vec + 3}
		for i := range 10 {
			r.kept = append(r.kept, 19+i)
		}
	default:
		return nil, fmt.Errorf("unsupported CPU %s", arch)
	}
	for i := range 8 {
		r.params = append(r.params, Vec+i)
	}
	for _, p := range r.params {
		r.regs[p] = value{p, 8}
		if p >= Vec {
			r.regs[p] = value{p, 32}
		}
	}
	for at := 0; at < len(code); {
		in, err := decode(code[at:])
		if err != nil {
			return nil, fmt.Errorf("at %#x: %w", at, err)
		}
		if arch == "arm64" && probes(code, at) {
			in = insn{size: 4, base: noReg, from: noReg, to: noReg}
		}
		r.meet(uint64(at))
		if err := r.step(in, uint64(at)); err != nil {
			return nil, fmt.Errorf("at %#x: %w", at, err)
		}
		at += in.size
	}
	r.finish()
	return r.fn, nil
}

var errUnusual = errors.New("unusual code")

func (r *reader) use(reg, n int) error {
	if r.stale[reg] && !r.own[reg] {
		// Something else came before the arguments were saved, such as a
		// profiler's call. They may be anywhere.
		return errUnusual
	}
	if v, ok := r.regs[reg]; ok {
		r.fn.Used[v.reg] = max(r.fn.Used[v.reg], min(n, v.size))
	}
	if v, ok := r.upper[reg]; ok && n > 4 {
		r.fn.Used[v.reg] = max(r.fn.Used[v.reg], min(n-4, v.size))
	}
	return nil
}

func (r *reader) set(reg int) {
	delete(r.regs, reg)
	delete(r.upper, reg)
	delete(r.sums, reg)
	delete(r.stale, reg)
	delete(r.addrs, reg)
	r.own[reg] = true
}

// meet has only those registers in own that each way to a place has written.
func (r *reader) meet(pc uint64) {
	there, ok := r.later[pc]
	if r.ended {
		r.own = map[int]bool{}
		maps.Copy(r.own, there)
	} else if ok {
		maps.DeleteFunc(r.own, func(g int, _ bool) bool { return !there[g] })
	}
}

func (r *reader) saved(arg int) bool {
	for _, v := range r.slots {
		if v.reg == arg {
			return true
		}
	}
	return false
}

// escapes gives up on the place that a register points to.
func (r *reader) escapes(reg int) {
	if a, ok := r.addrs[reg]; ok {
		r.taken = append(r.taken, a)
	}
}

// passes follows the addresses that a call gets.
func (r *reader) passes(ret uint64) {
	for g, a := range r.addrs {
		if slices.Contains(r.scratch, g) {
			continue
		}
		saved := a >= r.stackArgs
		for o, v := range r.slots {
			saved = saved || a >= o && a < o+int64(v.size)
		}
		if !saved || !slices.Contains(r.params, g) || r.only == nil || !r.only(ret, g == r.params[0]) {
			r.escapes(g)
		}
	}
	clear(r.addrs)
}

// place returns where a memory operand is, if it's in the frame or above it.
func (r *reader) place(in insn) (int64, bool) {
	switch {
	case in.base == sp && r.hasSP:
		return r.sp + in.off, true
	case in.base == fp && r.hasFP:
		return r.fp + in.off, true
	}
	a, ok := r.addrs[in.base]
	return a + in.off, ok
}

func (r *reader) step(in insn, pc uint64) error {
	if in.push {
		r.sp += in.sp
	}
	where, framed := r.place(in)
	if in.mem != none && !framed && in.base >= 0 {
		if err := r.use(in.base, 8); err != nil {
			return err
		}
	}
	r.fn.Aligned = r.fn.Aligned || in.flow == call || in.mem != none && framed && in.n >= 16
	switch {
	case in.mem == none:
	case !framed:
		r.fn.Writes = r.fn.Writes || in.mem == store
	case where >= r.stackArgs:
		if in.mem == store {
			r.fn.StackDirty = true
		}
		r.fn.Stack = max(r.fn.Stack, where+int64(in.n*max(len(in.regs), 1))-r.stackArgs)
	}

	if in.some {
		if in.mem == store {
			in.reads = append(in.reads, in.regs...)
			in.mem = address
		} else {
			in.writes = append(in.writes, in.regs...)
		}
		in.regs = nil
	}

	for _, g := range in.reads {
		if err := r.use(g, max(16, in.n)); err != nil {
			return err
		}
		r.escapes(g)
	}

	var got value
	if in.from != noReg {
		if r.stale[in.from] && !r.own[in.from] {
			return errUnusual
		}
		if in.half > 0 {
			if r.stale[in.to] && !r.own[in.to] {
				return errUnusual
			}
			r.escapes(in.from)
		}
		got = r.regs[in.from]
	}
	for i, g := range in.regs {
		at := where + int64(i*in.n)
		if in.mem == load {
			r.set(g)
			if v, ok := r.slots[at]; ok && framed && r.first && v.size >= in.n {
				r.regs[g] = value{v.reg, in.n}
			}
			continue
		}
		if err := r.use(g, in.n); err != nil {
			return err
		}
		r.escapes(g)
		v, ok := r.regs[g]
		if _, taken := r.slots[at]; ok && framed && !taken && r.first {
			r.slots[at] = value{v.reg, min(v.size, in.n)}
			if v, ok := r.upper[g]; ok && in.n == 8 {
				r.slots[at+4] = v
			}
			r.fn.End = pc + uint64(in.size)
		} else if framed {
			r.dirty = append(r.dirty, Slot{at, in.n})
		}
	}
	at, copied := r.addrs[in.from]
	if in.by > 0 {
		n, ok := r.sums[in.by-1]
		if in.sp, in.lost = n, !ok; in.down {
			in.sp = -n
		}
	}
	if in.part > 0 {
		was, ok := r.sums[in.writes[0]]
		in.set, in.known = was&^(0xffff<<(in.part-1))|in.set, ok
	}
	for _, g := range in.writes {
		r.set(g)
		if in.known {
			r.sums[g] = in.set
		}
	}
	switch {
	case !framed:
	case in.mem == address && !in.some && len(in.writes) == 1:
		r.addrs[in.writes[0]] = where
	case in.mem == address:
		r.taken = append(r.taken, where)
	case in.mem == store && len(in.regs) == 0:
		r.dirty = append(r.dirty, Slot{where, in.n})
	}
	low, up := r.regs[in.to], r.upper[in.from]
	switch in.half {
	case 1:
		up = r.upper[in.to]
	case 2:
		got, up = value{low.reg, min(low.size, 4)}, value{got.reg, min(got.size, 4)}
	}
	if in.to != noReg {
		r.set(in.to)
		if up.size > 0 && (in.half > 0 || in.n == 8) {
			r.upper[in.to] = up
		}
		if got.size > 0 {
			r.regs[in.to] = value{got.reg, min(got.size, in.n)}
			if !r.saved(got.reg) {
				delete(r.own, in.to)
			}
			if slices.Contains(r.kept, in.to) {
				if err := r.use(in.to, in.n); err != nil {
					return err
				}
			}
		}
		if copied && in.half == 0 {
			r.addrs[in.to] = at
		}
	}

	if in.upper {
		for g, v := range r.regs {
			if g >= Vec {
				r.regs[g] = value{v.reg, min(v.size, 16)}
			}
		}
	}
	if in.frame {
		r.fp, r.hasFP = r.sp+in.off, r.hasSP
	}
	if !in.push {
		r.sp += in.sp
	}
	if in.lost {
		r.hasSP = false
	}
	switch {
	case in.flow == call:
		r.fn.Loose = r.fn.Loose || (r.sp+r.stackArgs)%16 != 0 // what hasSP doesn't know about is a multiple
		r.passes(pc + uint64(in.size))
	case in.flow == jump && !in.ret:
		for g := range r.addrs {
			r.escapes(g)
		}
	}
	if in.flow != next {
		clear(r.addrs)
	}
	r.ended = in.flow == jump && !in.cond
	if in.jump > 0 {
		to := pc + uint64(in.jump)
		if there, ok := r.later[to]; ok {
			maps.DeleteFunc(there, func(g int, _ bool) bool { return !r.own[g] })
		} else {
			r.later[to] = maps.Clone(r.own)
		}
	}
	switch {
	case in.flow == next:
	case in.flow == jump && in.jump < 0 && r.first && len(r.slots) == 0:
		r.hasSP = false // a loop that makes room for a large frame
	default:
		if r.first {
			r.first, r.body = false, r.sp
		}
		if in.ret { // what comes next still has the whole frame
			r.sp = r.body
		}
		clear(r.regs)
		clear(r.upper)
		clear(r.sums)
		if in.flow == call {
			for _, p := range r.params {
				r.stale[p] = !slices.Contains(r.results, p)
			}
		}
	}
	return nil
}

func (r *reader) finish() {
	for _, a := range r.taken {
		r.fn.StackDirty = r.fn.StackDirty || a >= r.stackArgs
	}
	var offs []int64
	for o := range r.slots {
		offs = append(offs, o)
	}
	slices.Sort(offs)
	end, taken := int64(0), false
	for _, o := range offs {
		s := Slot{o, r.slots[o].size}
		// Who has the address of an object's start can also reach the parts
		// after it.
		taken = taken && o == end || slices.ContainsFunc(r.taken, func(a int64) bool { return a >= o && a < o+int64(s.Size) })
		end = o + int64(s.Size)
		dirty := slices.ContainsFunc(r.dirty, func(d Slot) bool { return d.Off < end && d.Off+int64(d.Size) > o })
		if g := r.slots[o].reg; !taken && !dirty && s.Size > r.fn.Saved[g].Size {
			r.fn.Saved[g] = s
		}
	}
}

// Lost reports whether an argument can't be recovered after the call has
// begun.
func (f *Func) Lost() bool {
	if f.StackDirty {
		return true
	}
	for r, n := range f.Used {
		if f.Saved[r].Size < n || n > 16 {
			return true
		}
	}
	return false
}

// Fits reports whether the arguments that old was called with are enough to
// call f.
func (f *Func) Fits(old *Func) bool {
	for r, n := range f.Used {
		if old.Saved[r].Size < n {
			return false
		}
	}
	return f.Stack <= old.Stack
}

// Called returns the address that the call before a return address goes to,
// from the 8 bytes before it, or the address of the pointer that it goes
// through. It reports false if that isn't fixed.
func Called(arch string, before []byte, ret uint64) (at uint64, pointer, ok bool) {
	w := le.Uint32(before[4:])
	switch {
	case arch == "amd64" && (before[3] == 0xe8 || before[2] == 0xff && before[3] == 0x15):
		return ret + uint64(int64(int32(w))), before[3] == 0x15, true
	case arch == "arm64" && w&0xfc000000 == 0x94000000:
		return ret - 4 + uint64(int64(int32(w<<6)>>4)), false, true
	}
	return 0, false, false
}

// Through returns the address of the pointer that a jump to a library's
// function goes through. code is what is at the address at.
func Through(arch string, code []byte, at uint64) (uint64, bool) {
	if arch == "arm64" { // adrp x16, page; ldr x17, [x16, offset]
		if le.Uint32(code) == 0xd503245f { // bti c
			code, at = code[4:], at+4
		}
		page, ldr := le.Uint32(code), le.Uint32(code[4:])
		if page&0x9f00001f != 0x90000010 || ldr&0xffc003ff != 0xf9400211 {
			return 0, false
		}
		off := int64(int32(page<<8)>>13<<2 | int32(page>>29&3))
		return at&^0xfff + uint64(off<<12) + uint64(ldr>>10&0xfff)*8, true
	}
	i := 0
	if le.Uint32(code) == 0xfa1e0ff3 { // endbr64
		i = 4
	}
	if code[i] == 0xf2 { // bnd
		i++
	}
	if code[i] != 0xff || code[i+1] != 0x25 {
		return 0, false
	}
	return at + uint64(i) + 6 + uint64(int64(int32(le.Uint32(code[i+2:])))), true
}
