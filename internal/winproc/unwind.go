package winproc

import (
	"cmp"
	"encoding/binary"
	"slices"
	"sort"
)

var le = binary.LittleEndian

// Memory is that of a process.
type Memory interface {
	Read(at uint64, n int) ([]byte, error)
}

// Registers of a thread, in the order in which x86-64 numbers them.
type Registers struct {
	R  [16]uint64
	PC uint64
}

const (
	rsp = 4
	rbp = 5
)

const chained = 4 // flag: the unwind information goes on elsewhere

// Table says how to leave the functions of a module, or of a patch. Addresses in it count
// from Base.
type Table struct {
	Base, From, To uint64 // To is behind the last code
	Entries        []byte // of 12 bytes, sorted
}

// entry returns where a function is that an address belongs to, and its unwind information.
func (t *Table) entry(pc uint64) (from, info uint64, ok bool) {
	at := uint32(pc - t.Base)
	lo, hi := 0, len(t.Entries)/12
	for lo < hi {
		if mid := (lo + hi) / 2; le.Uint32(t.Entries[12*mid:]) <= at {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return 0, 0, false
	}
	e := t.Entries[12*(lo-1):]
	return t.Base + uint64(le.Uint32(e)), t.Base + uint64(le.Uint32(e[8:])), at < le.Uint32(e[4:])
}

// walker follows the calls of a stopped thread.
type walker struct {
	Memory
	tables []*Table // sorted
}

// Call is where a thread is, or will go on.
type Call struct {
	PC uint64
	At uint64 // where the stack has that address, or 0
	SP uint64
}

// walk returns the calls of a thread, the latest first, and whether these are all.
func (w *walker) walk(r Registers) (out []Call, all bool) {
	const most = 100_000
	at := uint64(0)
	for len(out) < most {
		if r.PC == 0 {
			return out, true
		}
		out = append(out, Call{r.PC, at, r.R[rsp]})
		was := r.R[rsp]
		var ok bool
		if at, ok = w.leave(&r, len(out) == 1); !ok || r.R[rsp] <= was {
			return out, false
		}
	}
	return out, false
}

func (w *walker) word(at uint64) (uint64, bool) {
	b, err := w.Read(at, 8)
	if err != nil {
		return 0, false
	}
	return le.Uint64(b), true
}

// leave turns the registers into those after the current function has returned. It returns
// where the stack had the address.
func (w *walker) leave(r *Registers, latest bool) (at uint64, ok bool) {
	t := w.table(r.PC)
	if t == nil {
		return 0, false
	}
	from, info, found := t.entry(r.PC)
	if !found { // it changes no register, and calls nothing
		return w.pop(r)
	}
	if latest {
		if at, ok := w.ending(r, from); ok {
			return at, true
		}
	}
	for off := r.PC - from; ; off = 1 << 32 {
		machine, next, ok := w.undo(r, t.Base, info, off)
		if !ok {
			return 0, false
		} else if machine != 0 {
			return machine, true
		} else if next == 0 {
			return w.pop(r)
		}
		info = next
	}
}

func (w *walker) pop(r *Registers) (at uint64, ok bool) {
	at = r.R[rsp]
	r.PC, ok = w.word(at)
	r.R[rsp] += 8
	return at, ok
}

// undo reverts what the start of a function did, as far as it has run. machine is where the
// processor put the address, if it did. next is the unwind information of the part of the
// function that this one belongs to.
func (w *walker) undo(r *Registers, base, info, off uint64) (machine, next uint64, ok bool) {
	head, err := w.Read(info, 4)
	if err != nil {
		return 0, 0, false
	}
	version, flags, count := head[0]&7, head[0]>>3, int(head[2])
	frame, shift := head[3]&15, uint64(head[3]>>4)*16
	if version != 1 && version != 2 {
		return 0, 0, false
	}
	codes, err := w.Read(info+4, 2*(count+count&1)+12*int(flags&chained)/chained)
	if err != nil {
		return 0, 0, false
	}
	short := func(i int) uint64 { return uint64(le.Uint16(codes[2*i+2:])) }
	long := func(i int) uint64 { return uint64(le.Uint32(codes[2*i+2:])) }
	const (
		push = iota
		large
		small
		setFrame
		save
		saveFar
		epilog
		spare
		vector
		vectorFar
		byProcessor
	)
	size := func(i int) int {
		switch op, more := codes[2*i+1]&15, codes[2*i+1]>>4; op {
		case large:
			return 2 + int(min(more, 1))
		case save, epilog, vector:
			return 2
		case saveFar, spare, vectorFar:
			return 3
		}
		return 1
	}
	frameAt := r.R[rsp]
	for i := 0; i < count; i += size(i) {
		if i+size(i) > count {
			return 0, 0, false
		}
		if codes[2*i+1]&15 == setFrame && uint64(codes[2*i]) <= off {
			frameAt = r.R[frame] - shift
		}
	}
	for i := 0; i < count; i += size(i) {
		op, more := codes[2*i+1]&15, codes[2*i+1]>>4
		if uint64(codes[2*i]) > off && op != epilog {
			continue
		}
		good := true
		switch op {
		case push:
			r.R[more], good = w.word(r.R[rsp])
			if more != rsp {
				r.R[rsp] += 8
			}
		case large:
			if more == 0 {
				r.R[rsp] += 8 * short(i)
			} else {
				r.R[rsp] += long(i)
			}
		case small:
			r.R[rsp] += 8*uint64(more) + 8
		case setFrame:
			r.R[rsp] = r.R[frame] - shift
		case save:
			r.R[more], good = w.word(frameAt + 8*short(i))
		case saveFar:
			r.R[more], good = w.word(frameAt + long(i))
		case byProcessor:
			machine = r.R[rsp] + 8*uint64(more)
			if r.PC, good = w.word(machine); good {
				r.R[rsp], good = w.word(machine + 24)
			}
		case epilog, vector, vectorFar:
		default:
			good = false
		}
		if !good {
			return 0, 0, false
		}
	}
	if flags&chained != 0 {
		next = base + uint64(le.Uint32(codes[2*(count+count&1)+8:]))
	}
	return machine, next, true
}

// ending leaves a function that is at its end already, where its unwind information doesn't
// hold any more. It returns false elsewhere.
func (w *walker) ending(r *Registers, from uint64) (at uint64, ok bool) {
	b, err := w.Read(r.PC, 48)
	if err != nil {
		return 0, false
	}
	is := *r
	this, _ := w.whole(from)
	number := func(n int) uint64 {
		if n == 1 {
			return uint64(int8(b[0]))
		}
		return uint64(int64(int32(le.Uint32(b))))
	}
	switch {
	case b[0] == 0x48 && b[1] == 0x83 && b[2] == 0xc4: // add rsp, 8 bits
		b = b[3:]
		is.R[rsp] += number(1)
		b = b[1:]
	case b[0] == 0x48 && b[1] == 0x81 && b[2] == 0xc4: // add rsp, 32 bits
		b = b[3:]
		is.R[rsp] += number(4)
		b = b[4:]
	case b[0]&0xfe == 0x48 && b[1] == 0x8d && b[2]>>3&7 == rsp && b[2]>>6 != 3 && b[2]&7 != rsp: // lea rsp, [register+n]
		base, size := b[2]&7|b[0]&1<<3, int(b[2]>>6)
		if size == 0 && b[2]&7 == rbp {
			return 0, false
		}
		b, is.R[rsp] = b[3:], is.R[base]
		if size = []int{0, 1, 4}[size]; size > 0 {
			is.R[rsp] += number(size)
		}
		b = b[size:]
	}
	for len(b) >= 16 {
		high := byte(0)
		if b[0]&0xf6 == 0x40 && b[1]&0xf8 == 0x58 {
			high, b = b[0]&1<<3, b[1:]
		}
		switch {
		case b[0]&0xf8 == 0x58: // pop
			reg := b[0]&7 | high
			b = b[1:]
			v, ok := w.word(is.R[rsp])
			if !ok {
				return 0, false
			}
			is.R[rsp] += 8
			is.R[reg] = v
			continue
		case b[0] == 0xc3, b[0] == 0xc2, b[0] == 0xf3 && b[1] == 0xc3:
		case b[0] == 0xe9 || b[0] == 0xeb: // to another function
			here := r.PC + uint64(48-len(b))
			n, to := 4, here
			if b[0] == 0xeb {
				n = 1
			}
			b = b[1:]
			to += 1 + uint64(n) + number(n)
			if other, ok := w.whole(to); ok && other == this {
				return 0, false
			}
		case b[0] == 0xff && b[1] == 0x25, b[0]&0xf8 == 0x48 && b[1] == 0xff && b[2]>>3&7 == 4:
		default:
			return 0, false
		}
		at, ok = w.pop(&is)
		*r = is
		return at, ok
	}
	return 0, false
}

// whole returns where the function begins that an address is in, also if the address is in
// a part of it that is elsewhere.
func (w *walker) whole(pc uint64) (from uint64, ok bool) {
	t := w.table(pc)
	if t == nil {
		return 0, false
	}
	from, info, ok := t.entry(pc)
	for ok {
		head, err := w.Read(info, 4)
		if err != nil || head[0]>>3&chained == 0 {
			return from, err == nil
		}
		up, err := w.Read(info+4+2*uint64(head[2]+head[2]&1), 12)
		if err != nil {
			return 0, false
		}
		from, info = t.Base+uint64(le.Uint32(up)), t.Base+uint64(le.Uint32(up[8:]))
	}
	return 0, false
}

// table returns the one with the code at an address, or nil.
func (w *walker) table(pc uint64) *Table {
	i := sort.Search(len(w.tables), func(i int) bool { return w.tables[i].To > pc })
	if i == len(w.tables) || pc < w.tables[i].From {
		return nil
	}
	return w.tables[i]
}

func sortTables(tables []*Table) {
	slices.SortFunc(tables, func(a, b *Table) int { return cmp.Compare(a.To, b.To) })
}
