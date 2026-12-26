package obj

import (
	"bytes"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Matches reports whether code from a linked program is this function. The
// linker filled in addresses and may have simplified how they are reached.
// Jumps may be shorter and padding different if the program's object file
// holds all functions in one section.
func (a *Atom) Matches(code []byte, arm64 bool) bool {
	a = a.first()
	if arm64 {
		return a.matchesARM(code)
	}
	return a.matches(code) || slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Kind == TLSPair32 || r.Kind == TLSModule32 }) && a.localTLS().matches(code)
}

// first returns the function without the thunks that gcc puts behind it.
func (a *Atom) first() *Atom {
	if len(a.Names) == 0 || a.Names[0].Size == 0 || a.Names[0].Size >= uint64(len(a.Data)) {
		return a
	}
	b := *a
	b.Data = a.Data[:a.Names[0].Size]
	if i := slices.IndexFunc(a.Relocs, func(r Reloc) bool { return r.Off >= uint64(len(b.Data)) }); i >= 0 {
		b.Relocs = a.Relocs[:i]
	}
	return &b
}

func (a *Atom) matches(code []byte) bool {
	type branch struct{ from, to int64 }
	var branches []branch
	at := map[int64]int64{} // where an instruction is in the program
	skip := func(b []byte, i int) int {
		for i < len(b) {
			in, ok := x86.Decode(b[i:])
			if !ok || in.Kind != x86.Nop {
				break
			}
			i += in.Len
		}
		return i
	}
	i, j, rs := 0, 0, a.Relocs
	for {
		for k, end := i, skip(a.Data, i); k <= end; k++ { // a jump may lead to any of the nops
			at[int64(k)] = int64(j)
		}
		i, j = skip(a.Data, i), skip(code, j)
		at[int64(i)] = int64(j)
		if i >= len(a.Data) || j >= len(code) {
			break
		}
		x, ok := x86.Decode(a.Data[i:])
		y, ok2 := x86.Decode(code[j:])
		if !ok || !ok2 {
			return false
		}
		for len(rs) > 0 && rs[0].Off < uint64(i) {
			rs = rs[1:]
		}
		var in []Reloc
		for _, r := range rs {
			if r.Off >= uint64(i+x.Len) {
				break
			}
			in = append(in, r)
		}
		simpler := len(in) > 0 && (in[0].Kind == GOTPCRel32 || in[0].Kind == TPOffGOT32)
		switch {
		case simpler && (x.Len == y.Len || x.Kind == x86.JumpAny && y.Kind == x86.Jump):
		case x.Kind != y.Kind || x.Cond != y.Cond:
			return false
		case x.Kind == x86.Jump || x.Kind == x86.JumpIf || x.Kind == x86.Call:
			if len(in) == 0 {
				branches = append(branches, branch{int64(i+x.Len) + x.Rel, int64(j+y.Len) + y.Rel})
			}
		case x.Len != y.Len:
			return false
		default:
			p, q := bytes.Clone(a.Data[i:i+x.Len]), bytes.Clone(code[j:j+y.Len])
			for _, r := range in {
				n := 4
				if r.Kind.Wide() {
					n = 8
				}
				o := int(r.Off) - i
				clear(p[o:min(o+n, len(p))])
				clear(q[o:min(o+n, len(q))])
			}
			if !bytes.Equal(p, q) {
				return false
			}
		}
		i, j = i+x.Len, j+y.Len
	}
	if i < len(a.Data) || j < len(code) {
		return false
	}
	for _, b := range branches {
		to, ok := at[b.from]
		if !ok || to != b.to && (b.to < 0 || skip(code, int(to)) != skip(code, int(b.to))) {
			return false
		}
	}
	return true
}

// matchesARM looks at every instruction that needs no address. macOS's linker
// may turn some of the others into a nop or a load from a fixed place.
func (a *Atom) matchesARM(code []byte) bool {
	if len(code) < len(a.Data) {
		return false
	}
	linked := map[uint64]bool{}
	for _, r := range a.Relocs {
		linked[r.Off&^3] = true
	}
	for i := 0; i+4 <= len(a.Data); i += 4 {
		x, y := le.Uint32(a.Data[i:]), le.Uint32(code[i:])
		if x != y && !linked[uint64(i)] && y != 0xd503201f && y&0x3b000000 != 0x18000000 {
			return false
		}
	}
	return true
}
