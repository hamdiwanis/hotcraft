package obj

import (
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Alike reports whether code from a linked program may be this function,
// compiled without -fPIC and with jump tables. The compiler reaches variables in
// another way then, but takes the same decisions, calls and constants. address
// reports whether a number may be a place in the program.
func (a *Atom) Alike(code []byte, arm64 bool, address func(uint64) bool) bool {
	if a.Matches(code, arm64) {
		return true
	}
	a = a.first()
	free, threads := true, false
	for _, r := range a.Relocs {
		free = free && (r.Kind == Call32 || r.Kind == Call26)
		threads = threads || r.ThreadLocal
	}
	if arm64 {
		macOS := strings.HasPrefix(a.Section, "__") // hcc's options change no code there
		return !free && !macOS || tableARM(code)
	}
	is, was := outline(a.Data, a.Relocs, address), outline(code, nil, address)
	if is == nil || was == nil || was.table && !is.table {
		return true
	}
	if threads {
		was.places = nil // from the start of the thread's block
	}
	return is.calls == was.calls && slices.Equal(is.jumps, was.jumps) && slices.Equal(is.values, was.values) && (!free || len(is.places) == len(was.places)) && is.reaches(was)
}

// outlined is what a function's code has, whatever the order.
type outlined struct {
	table  bool // it jumps to an address that it calculates
	calls  int
	jumps  []int64 // the conditions
	values []int64
	places []int64 // what it adds to registers. The compiler has several ways to write that
}

// reaches reports whether it adds all that the other one does. It may also add
// the offsets in variables that it has the address of.
func (l *outlined) reaches(o *outlined) bool {
	left := l.places
	for _, v := range o.places {
		i := slices.Index(left, v)
		if i < 0 {
			return false
		}
		left = left[i+1:]
	}
	return true
}

// outline returns nil for code that hotcraft can't read.
func outline(code []byte, relocs []Reloc, address func(uint64) bool) *outlined {
	l := &outlined{}
	add := func(to *[]int64, v int64) {
		if v != 0 && !address(uint64(v)) && !address(uint64(uint32(v))) {
			*to = append(*to, v)
		}
	}
	for i := 0; i < len(code); {
		in, ok := x86.Decode(code[i:])
		if !ok {
			return nil
		}
		b := code[i : i+in.Len]
		i += in.Len
		var linked, thread bool
		for ; len(relocs) > 0 && relocs[0].Off < uint64(i); relocs = relocs[1:] {
			linked = linked || relocs[0].Off >= uint64(i-in.Imm)
			thread = thread || relocs[0].Sym != nil && relocs[0].Sym.Name == "__tls_get_addr"
		}
		add(&l.places, in.Off)
		switch in.Kind {
		case x86.JumpAny:
			l.table = true
		case x86.JumpIf:
			l.jumps = append(l.jumps, int64(in.Cond&^1))
		case x86.Call, x86.CallAny:
			if !thread {
				l.calls++
			}
		case x86.Other:
			switch stack := len(b) > 2 && b[0] == 0x48 && b[2]&7 == 4; {
			case in.Imm == 0 || linked || in.Sum && stack:
			case in.Sum:
				add(&l.places, in.Constant(b))
			default:
				add(&l.values, in.Constant(b))
			}
		}
	}
	for _, s := range [][]int64{l.jumps, l.values, l.places} {
		slices.Sort(s)
	}
	return l
}

func tableARM(code []byte) bool {
	for ; len(code) >= 4; code = code[4:] {
		if le.Uint32(code)&0xfffffc1f == 0xd61f0000 { // br
			return true
		}
	}
	return false
}
