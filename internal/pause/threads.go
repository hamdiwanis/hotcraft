package pause

import (
	"encoding/binary"
	"io"
	"runtime"
	"slices"
)

// Thread is a thread that was stopped for a moment: some registers, and a copy
// of the part of its stack that is in use. Without a program counter, it's a
// stack that no thread was on.
type Thread struct {
	PC, SP, FP, Link uint64
	Regs             []uint64
	Low              uint64 // where the memory of the stack begins
	From             uint64 // the address of Stack
	Stack            []byte
}

// Functions tells the program's functions apart, by an address in them.
type Functions struct {
	// Plain returns where a function begins that keeps a frame pointer, and its
	// variables on the stack, or 0.
	Plain func(pc uint64) uint64
	Other func(pc uint64) bool // whether it's another of the program's
	Mem   io.ReaderAt          // the program's memory
	Main  func(pc uint64) bool // whether it's main: what called that has nothing of the program above
}

// Registers reports whether a function that keeps a frame pointer has variables
// in registers, too. What it calls puts them on the stack if it needs those.
func (c Functions) Registers(pc uint64) bool { return saves(c.Plain(pc), c.Mem) }

// Call is what a call of a function of the program has on the stack.
type Call struct {
	Below    uint64 // a library that it called has what is between this and From
	From, To uint64
	FP       uint64   // its frame pointer
	PC       []uint64 // where it goes on, which can be at its end. More than one if old addresses lie around
	At       []uint64 // where on the stack those are, if a library was called
}

// Kept is what the unwind tables tell about a call, also what it does with the
// registers that it has to leave as they were.
type Kept struct {
	PC, FP uint64   // where it goes on, and its frame pointer there
	SP     uint64   // its stack pointer there, if it has called something
	Values []uint64 // what those hold that it uses itself
	Slots  []uint64 // where it has saved what its caller had in them
}

// Real returns the calls that the unwind tables know too, as far as those tell:
// an old address on the stack can look like a call.
func Real(calls []Call, kept map[uint64]Kept) (out []Call) {
	known := uint64(0)
	for to := range kept {
		known = max(known, to)
	}
	for _, c := range calls {
		real := c.To >= known
		for _, k := range kept {
			if k.FP == c.FP && slices.Contains(c.PC, k.PC) {
				real, c.PC, c.At, c.From = true, []uint64{k.PC}, nil, max(c.From, k.SP)
			}
		}
		if real {
			out = append(out, c)
		}
	}
	return out
}

// Missing reports whether the unwind tables know a call of the program that isn't
// among calls. What called main doesn't count.
func (c Functions) Missing(calls []Call, kept map[uint64]Kept) bool {
	main := ^uint64(0)
	if n := len(calls); n > 0 && c.Main != nil && c.Main(calls[n-1].PC[0]-1) {
		main = calls[n-1].To
	}
	for _, k := range kept {
		in := k.PC
		if k.SP != 0 {
			in--
		}
		if (c.Plain(in) != 0 || c.Other(in)) && k.SP < main && !slices.ContainsFunc(calls, func(a Call) bool { return a.FP == k.FP && slices.Contains(a.PC, k.PC) }) {
			return true
		}
	}
	return false
}

// Known lists the calls as Calls does, which can't always be sure. kept has to
// have all of them.
func (t *Thread) Known(c Functions, kept map[uint64]Kept) (out []Call, ok bool) {
	if c.Other(t.PC) || c.Plain(t.PC) != 0 && !settled(t.PC, c) {
		return nil, false
	}
	var ends []uint64
	for to := range kept {
		ends = append(ends, to)
	}
	slices.Sort(ends)
	below := t.From
	for _, to := range ends {
		k := kept[to]
		in := k.PC
		if k.SP != 0 {
			in--
		}
		if c.Other(in) {
			return nil, false
		} else if c.Plain(in) != 0 {
			out = append(out, Call{Below: below, From: max(below, k.SP), To: to, FP: k.FP, PC: []uint64{k.PC}})
		}
		below = to
	}
	return out, true
}

const untagged = 1<<48 - 1

func (t *Thread) at(i int) uint64 { return binary.LittleEndian.Uint64(t.Stack[i:]) }

// Pointers lists the places on the stack that hold a pointer into a piece of
// memory, and those pointers without a tag in the upper 16 bits. They can be at
// any address, as in a packed struct. The place of one in a register is 0.
func (t *Thread) Pointers(into [][2]uint64) (out [][2]uint64) {
	hit := func(v uint64) bool {
		return slices.ContainsFunc(into, func(p [2]uint64) bool { return v >= p[0] && v < p[1] })
	}
	for _, v := range t.Regs {
		if v &= untagged; hit(v) {
			out = append(out, [2]uint64{0, v})
		}
	}
	for i := 0; i+8 <= len(t.Stack); i++ {
		if v := t.at(i) & untagged; hit(v) {
			out = append(out, [2]uint64{t.From + uint64(i), v})
		}
	}
	return out
}

// Has reports whether an address is on the stack, or in the part of its memory
// that isn't in use.
func (t *Thread) Has(at uint64, mem io.ReaderAt) bool {
	if at >= t.From {
		return at < t.From+uint64(len(t.Stack))
	}
	if at < t.Low {
		return false
	}
	b := make([]byte, 1<<16)
	for at < t.From { // a guard page ends a stack
		n, err := mem.ReadAt(b[:min(uint64(len(b)), t.From-at)], int64(at))
		if n == 0 || err != nil {
			return false
		}
		at += uint64(n)
	}
	return true
}

// Calls lists the calls of the program that the thread is in, the latest
// first. It fails if it can't be sure of them.
func (t *Thread) Calls(c Functions) (out []Call, ok bool) {
	if t.SP < t.From { // no thread runs on this stack now
		return nil, false
	}
	seen := map[uint64]bool{}
	returns := func(v uint64) bool { // to the instruction after a call
		if is, ok := seen[v]; ok {
			return is
		}
		b := make([]byte, 8)
		n, _ := c.Mem.ReadAt(b, int64(v-8))
		seen[v] = n == 8 && isCall(b)
		return seen[v]
	}
	// A call that never returns can be the last instruction of a function: the
	// address behind it isn't in the next one.
	plain := func(back uint64) bool { return c.Plain(back-1) != 0 }
	end := t.From + uint64(len(t.Stack))
	at := func(a uint64) uint64 { return t.at(int(a - t.From)) }

	// Where there is a return address into the program. Old ones lie around, too.
	var calls []uint64
	other := end // the first one into code that can't be followed
	for a := (t.SP + 7) &^ 7; a+8 <= end; a += 8 {
		if v := at(a) & addressBits; c.Other(v-1) && returns(v) {
			other = min(other, a)
		} else if plain(v) && returns(v) {
			calls = append(calls, a)
		}
	}
	between := func(from, to uint64) (in []uint64) {
		for _, a := range calls {
			if a >= from && a < to {
				in = append(in, a)
			}
		}
		return in
	}
	frame := func(fp, from uint64) bool {
		return fp%8 == 0 && fp >= from && fp < end && fp+16 <= end && returns(at(fp+8)&addressBits)
	}
	// saved looks for the caller's frame pointer, which a library saves below
	// the address that it returns to if it uses the register itself.
	saved := func(from uint64) uint64 {
		for _, a := range between(from, end) {
			for b := a - 8; b >= from; b -= 8 {
				if fp := at(b); frame(fp, a+8) {
					return fp
				}
			}
		}
		return 0
	}

	first := func(fp uint64, in ...uint64) bool {
		by := at(fp+8) & addressBits
		return !plain(by) && !c.Other(by-1) && c.Main != nil && !slices.ContainsFunc(in, func(pc uint64) bool { return !c.Main(pc - 1) })
	}

	pc, fp, inside := t.PC, t.FP, c.Plain(t.PC) != 0
	if inside && !settled(pc, c) { // the frame pointer is still the caller's, or again
		pc = t.Link & addressBits
		if !plain(pc) || !returns(pc) {
			return nil, false
		}
	}
	if pc == 0 || c.Other(pc) {
		return nil, false
	}
	from, to := t.From, uint64(0)
	link := t.Link & addressBits
	if inside || link == 0 || !returns(link) {
		link = 0
	} else if c.Other(link - 1) {
		return nil, false
	}
	// A library function may have put the address that it returns to in its frame
	// record. An old one can be anywhere.
	if link != 0 && plain(link) && !(frame(fp, from) && at(fp+8)&addressBits == link) {
		size, sure := above(c.Plain(link-1), c.Mem)
		if !frame(fp, from) || !sure || slices.ContainsFunc(between(from, fp), func(a uint64) bool { return at(a)&addressBits == link }) {
			return nil, false
		}
		to = fp + 16 + size
		if out = append(out, Call{Below: from, From: from, To: to, FP: fp, PC: []uint64{link}}); first(fp, link) {
			return out, other >= fp+16
		}
		from, fp, pc = to, at(fp), at(fp+8)&addressBits
	}
	for below := from; ; from, fp, pc = to, at(fp), at(fp+8)&addressBits {
		if inside = inside || from > t.From; inside && plain(pc) {
			size, sure := above(c.Plain(pc-1), c.Mem)
			if !frame(fp, from) || !sure {
				return nil, false
			}
			to = fp + 16 + size
			out = append(out, Call{Below: below, From: from, To: to, FP: fp, PC: []uint64{pc}})
			if below = to; first(fp, pc) {
				return out, other >= fp+16
			}
			continue
		}
		if len(between(from, end)) == 0 {
			return out, other == end
		}
		if runtime.GOOS == "darwin" && fp == 0 && from > t.From { // what's above is the thread's own record
			return out, other >= from
		}
		if !frame(fp, from) {
			if fp = saved(from); fp == 0 {
				return nil, false
			}
		}
		to = fp + 16
		if in := between(from, fp); len(in) > 0 {
			f := Call{Below: below, From: in[0], FP: fp, At: in}
			for n, a := range in {
				pc := at(a) & addressBits
				f.PC = append(f.PC, pc)
				if size, sure := above(c.Plain(pc-1), c.Mem); !sure || n > 0 && to != fp+16+size {
					return nil, false
				} else {
					to = fp + 16 + size
				}
			}
			f.To = to
			out = append(out, f)
			if below = to; first(fp, f.PC...) {
				return out, other >= fp+16
			}
		}
	}
}
