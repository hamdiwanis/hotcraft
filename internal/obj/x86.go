package obj

import (
	"bytes"
	"cmp"
	"debug/elf"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// tails finds out how much of the instruction follows each PC-relative place:
// its addend counts from the end of the instruction.
func (a *Atom) tails() {
	ends := map[uint64]int{} // where a place ends, to what follows
	at := 0
	for at < len(a.Data) {
		in, ok := x86.Decode(a.Data[at:])
		if !ok {
			break
		}
		at += in.Len
		if tail := in.Len - in.Disp - 4; in.Disp > 0 && tail > 0 {
			ends[uint64(at-tail)] = tail
		}
	}
	for i := range a.Relocs {
		if r := &a.Relocs[i]; r.Kind == PCRel32 {
			r.Tail, r.Unread = uint8(ends[r.Off+4]), r.Off >= uint64(at)
		}
	}
}

// localTLS returns the function as the linker changes it for a program: without
// the calls that position-independent code makes to find its thread-locals.
func (a *Atom) localTLS() *Atom {
	self := []byte{0x64, 0x48, 0x8b, 0x04, 0x25, 0, 0, 0, 0} // mov %fs:0, %rax
	out := &Atom{Data: bytes.Clone(a.Data)}
	for i := 0; i < len(a.Relocs); i++ {
		r := a.Relocs[i]
		call := func(at, end uint64) bool {
			if i+1 == len(a.Relocs) || a.Relocs[i+1].Sym.Name != "__tls_get_addr" || a.Relocs[i+1].Off != at || end > a.Size {
				return false
			}
			i++
			return true
		}
		switch {
		case r.Kind == TLSPair32 && r.Off >= 4 && call(r.Off+8, r.Off+12):
			copy(out.Data[r.Off-4:], append(self, 0x48, 0x03, 0x05)) // add offset(%rip), %rax
			r = Reloc{Off: r.Off + 8, Kind: TPOffGOT32, Sym: r.Sym, Add: -4}
		case r.Kind == TLSModule32 && r.Off >= 3 && call(r.Off+5, r.Off+9):
			copy(out.Data[r.Off-3:], append(bytes.Repeat([]byte{0x66}, 3), self...))
			continue
		}
		out.Relocs = append(out.Relocs, r)
	}
	return out
}

func allRelocs(rela *elf.Section, refs []*Sym) ([]Reloc, error) {
	d, err := rela.Data()
	var out []Reloc
	for ; len(d) >= 24; d = d[24:] {
		if i := le.Uint64(d[8:]) >> 32; i < uint64(len(refs)) {
			out = append(out, Reloc{Off: le.Uint64(d), Sym: refs[i], Add: int64(le.Uint64(d[16:]))})
		}
	}
	slices.SortStableFunc(out, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
	return out, err
}
