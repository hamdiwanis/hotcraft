package link

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// ranges are parts of the executable that nothing may refer to anymore.
type ranges []old

type old struct {
	from, to uint64
	name     string
	reach    uint64 // the highest end up to here
}

func (r ranges) sorted() ranges {
	slices.SortFunc(r, func(a, b old) int { return cmp.Compare(a.from, b.from) })
	reach := uint64(0)
	for i := range r {
		reach = max(reach, r[i].to)
		r[i].reach = reach
	}
	return r
}

func (r ranges) at(addr uint64) *old {
	i, _ := slices.BinarySearchFunc(r, addr+1, func(o old, a uint64) int { return cmp.Compare(o.from, a) })
	for i--; i >= 0 && r[i].reach > addr; i-- {
		if addr < r[i].to {
			return &r[i]
		}
	}
	return nil
}

// strays looks for references that would still lead to the old place of
// something that moved or is gone. The objects of the sources tell about
// their own; this is about the rest: assembly, libraries in the executable,
// and shared libraries that use what the program exports.
func (w *whole) strays() error {
	var gone, local ranges
	names := map[string]bool{}
	drop := func(n string, k *Known, kind obj.Kind, exported bool) {
		if k == nil || slices.ContainsFunc(w.at[k.Addr], func(it *item) bool { return it.state != placed }) {
			return
		}
		names[n] = names[n] || exported
		if k.TLS {
			local = append(local, old{from: k.Addr, to: k.Addr + 1, name: n})
			return
		}
		to := k.Addr + 1 // whoever uses a function uses its start
		if kind != obj.Text {
			to = k.Addr + max(k.Size, 1)
		}
		gone = append(gone, old{from: k.Addr, to: to, name: n})
	}
	for _, it := range w.items {
		if it.state == placed {
			for _, n := range slices.Concat(it.names, w.inner[it.was]) {
				drop(n.Name, w.table(w.units[it.unit].Source, n.Global)[n.Name], it.a.Kind, n.Global)
			}
		}
	}
	var ours ranges // the executable's code and data that the objects describe
	for _, u := range w.units {
		for n, s := range u.Built.Defs {
			if s.Atom == nil {
				continue
			}
			k := w.table(u.Source, s.Global)[n]
			if k == nil {
				continue
			}
			ours = append(ours, old{from: k.Addr, to: k.Addr + max(k.Size, 1), name: n})
			d := u.Latest.Defs[n]
			if s.Global && len(w.latest[n]) == 0 || !s.Global && (d == nil || d.Global) && !w.private(s.Atom) {
				drop(n, k, s.Atom.Kind, s.Global)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	for n, exported := range names {
		if !exported || !w.held.Exports[n] {
			continue
		}
		used, err := w.held.Mentions(n)
		if err != nil {
			return err
		}
		if used || w.byName() {
			w.reason("a library may use %s, which moved or is gone", n)
		}
	}
	gone.sorted()
	local.sorted()
	ours.sorted()
	stray := func(where string, o *old) {
		w.reason("something in %s refers to %s, which moved or is gone", where, o.name)
	}
	for _, s := range w.held.Data {
		slots := strings.HasPrefix(strings.TrimLeft(s.Name, "._"), "got") || strings.HasPrefix(s.Name, "__auth_got") || s.Name == "__la_symbol_ptr"
		for i := int(-s.Addr & 7); i+8 <= len(s.Bytes); i += 8 {
			o, at := gone.at(le.Uint64(s.Bytes[i:])), s.Addr+uint64(i)
			switch {
			case o == nil || ours.at(at) != nil:
			case slots:
				gone = append(gone, old{from: at, to: at + 8, name: o.name}) // it matters if someone uses it
			default:
				stray(s.Name, o)
			}
		}
	}
	gone.sorted()
	for _, s := range w.held.Code {
		targets, offsets := targetsX86, offsetsX86
		if w.JumpSize == 4 {
			targets, offsets = targetsARM64, offsetsARM64
		}
		for i := 0; i < len(s.Bytes); {
			if o := ours.at(s.Addr + uint64(i)); o != nil {
				i = int(o.to - s.Addr)
				continue
			}
			end := i
			for end < len(s.Bytes) && ours.at(s.Addr+uint64(end)) == nil {
				end++
			}
			where := fmt.Sprintf("%s+%#x", s.Name, i)
			targets(s.Bytes[i:end], s.Addr+uint64(i), func(to uint64) {
				if o := gone.at(to); o != nil {
					stray(where, o)
				}
			})
			if len(local) > 0 {
				offsets(s.Bytes[i:end], 0, func(offset uint64) {
					if o := local.at(offset); o != nil {
						stray(where, o)
					}
				})
			}
			i = end
		}
	}
	return nil
}

// targetsX86 calls hit with every address that the code may refer to. It
// doesn't know where instructions begin, so there can be some that aren't.
func targetsX86(b []byte, addr uint64, hit func(uint64)) {
	for i := 1; i+4 <= len(b); i++ {
		op := b[i-1]
		to := addr + uint64(i) + 4 + uint64(int64(int32(le.Uint32(b[i:]))))
		switch {
		case op == 0xe8 || op == 0xe9 || i > 1 && b[i-2] == 0x0f && op&0xf0 == 0x80: // call, jmp, jcc
			hit(to)
		case op&0xc7 == 0x05: // [rip+d], and up to 4 more bytes in the instruction
			hit(to + 1)
			if !oneMore(b[:i-1]) {
				hit(to)
				hit(to + 2)
				hit(to + 4)
			}
		}
	}
}

// oneMore reports whether code ends with an opcode that has a single byte
// after its address, whatever comes before it. If one of these bytes may
// belong to the opcode, it can mean something else.
func oneMore(b []byte) bool {
	n := len(b) - 1
	return n >= 4 && bytes.IndexByte([]byte{0x6b, 0x80, 0x83, 0xc0, 0xc1, 0xc6}, b[n]) >= 0 &&
		b[n-1] != 0x0f && b[n-1] != 0x38 && b[n-1] != 0x3a && // more opcodes
		b[n-2] != 0xc5 && b[n-3] != 0xc4 && b[n-3] != 0x8f && b[n-4] != 0x62 && b[n-2] != 0xd5 // vex, xop, evex, rex2
}

// offsetsX86 does the same for thread-locals: fs:[d].
func offsetsX86(b []byte, _ uint64, hit func(uint64)) {
	for i := range b {
		for n := 3; b[i] == 0x64 && n <= 5 && i+n+4 <= len(b); n++ {
			hit(uint64(int64(int32(le.Uint32(b[i+n:])))))
		}
	}
}

func targetsARM64(b []byte, addr uint64, hit func(uint64)) {
	for i := 0; i+4 <= len(b); i += 4 {
		in, at := le.Uint32(b[i:]), addr+uint64(i)
		signed := func(v uint32, bits int) uint64 { return uint64(int64(int32(v<<(32-bits))) >> (32 - bits)) }
		switch {
		case in&0x7c000000 == 0x14000000: // b, bl
			hit(at + signed(in&0x3ffffff, 26)*4)
		case in&0x3b000000 == 0x18000000: // ldr, literal
			hit(at + signed(in>>5&0x7ffff, 19)*4)
		case in&0x9f000000 == 0x10000000: // adr
			hit(at + signed(in>>5&0x7ffff<<2|in>>29&3, 21))
		case in&0x9f000000 == 0x90000000: // adrp, then the rest of the address
			restARM64(b, i, at&^0xfff+signed(in>>5&0x7ffff<<2|in>>29&3, 21)<<12, hit)
		}
	}
}

// offsetsARM64 does the same for thread-locals: add x, x, high, lsl 12, then
// the rest of the offset.
func offsetsARM64(b []byte, _ uint64, hit func(uint64)) {
	for i := 0; i+4 <= len(b); i += 4 {
		if in := le.Uint32(b[i:]); in&0xffc00000 == 0x91400000 {
			restARM64(b, i, uint64(in>>10&0xfff)<<12, hit)
		}
	}
}

// restARM64 finds instructions that add the low bits to the register that the
// one at i wrote.
func restARM64(b []byte, i int, high uint64, hit func(uint64)) {
	for j := i + 4; j+4 <= len(b) && j <= i+64; j += 4 {
		next := le.Uint32(b[j:])
		if next>>5&31 != le.Uint32(b[i:])&31 {
			continue
		}
		if next&0x7f800000 == 0x11000000 { // add
			hit(high + uint64(next>>10&0xfff))
		} else if next&0x3b000000 == 0x39000000 { // a load or store scales its offset
			sh := next >> 30
			if sh == 0 && next&0x04800000 == 0x04800000 {
				sh = 4
			}
			hit(high + uint64(next>>10&0xfff)<<sh)
		}
	}
}
