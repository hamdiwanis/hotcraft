package link

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const (
	program = 0xaaaa00000000
	pool    = program - 0x3000000
	libs    = 0xffff00000000 // too far for a direct call
)

func arm64Program(t *testing.T, cc string) *Program {
	t.Helper()
	next := uint64(program)
	known := func() *Known {
		next += 0x100
		return &Known{Addr: next, Size: 0x80}
	}
	globals, locals := map[string]*Known{}, map[string]*Known{}
	for _, n := range []string{"_Z5firstv", "_Z5labelv", "_Z6factori", "_Z4stepi", "_Z7guardedi", "_Z7pointerv", "_Z7outsidei", "_ZTW5calls", "total", "DW.ref.__gxx_personality_v0", "DW.ref._ZTIi"} {
		globals[n] = known()
	}
	for _, n := range []string{"_ZL5inneri", "_ZL5count", "_ZL5scale"} {
		locals[n] = known()
	}
	globals["calls"] = &Known{Addr: 16, TLS: true}
	p := &Program{
		Globals: globals, Locals: map[string]map[string]*Known{"a.cpp": locals}, Objects: map[string]*obj.File{},
		Lookup: func(name string) (uint64, error) { return libs + uint64(len(name))<<8, nil },
		Page:   4096, JumpSize: 4, Code: pool, CodeEnd: pool + 1<<24, DataAt: pool + 1<<24, DataEnd: pool + 2<<24,
	}
	p.Baseline("a.cpp", arm64File(t, "before", cc))
	return p
}

func arm64File(t *testing.T, name, cc string) *obj.File {
	t.Helper()
	f, err := obj.Open(filepath.Join("testdata/arm64", name+"-"+cc+".elf"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// reads lists what a function calls and which addresses it computes. A pointer
// in the patch's own memory is followed.
func reads(p *Patch, from, size uint64) (out []string) {
	memory := func(addr uint64) uint64 {
		if d := addr - p.DataAddr; d < uint64(len(p.Data)) {
			return le.Uint64(p.Data[d:])
		}
		return 0
	}
	page := map[uint32]uint64{}
	for pc := from; pc < from+size; pc += 4 {
		in := le.Uint32(p.Code[pc-p.CodeAddr:])
		rd, rn, imm := in&31, in>>5&31, uint64(in>>10&0xfff)
		base, known := page[rn]
		switch {
		case in>>26 == 0x25: // bl
			to := pc + uint64(int64(int32(in<<6))>>4)
			if d := to - p.CodeAddr; d < uint64(len(p.Code)) && le.Uint64(p.Code[d:]) == 0xd61f020058000050 { // ldr x16, #8; br x16
				to = le.Uint64(p.Code[d+8:])
			}
			out = append(out, fmt.Sprintf("call %#x", to))
		case in&0x9f000000 == 0x90000000: // adrp
			page[rd] = pc&^0xfff + uint64(int64(int32(in<<8)>>13<<2|int32(in>>29&3))<<12)
		case known && in&0xffc00000 == 0x91000000: // add
			out = append(out, fmt.Sprintf("address %#x", base+imm))
		case known && in&0xffc00000 == 0xf9400000: // ldr x
			out = append(out, fmt.Sprintf("pointer %#x", memory(base+imm<<3)))
		case known && in&0x3b000000 == 0x39000000: // another load or store
			out = append(out, fmt.Sprintf("address %#x", base+imm<<(in>>30)))
		}
	}
	return out
}

func TestArm64(t *testing.T) {
	for _, cc := range []string{"gcc", "clang"} {
		t.Run(cc, func(t *testing.T) {
			p := arm64Program(t, cc)
			patch, err := p.Link([]Change{{Source: "a.cpp", New: arm64File(t, "after", cc)}})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := patch.Names(), []string{"_Z4stepi", "_Z5firstv", "_Z7guardedi"}; !slices.Equal(got, want) {
				t.Fatalf("changed: %v, want %v", got, want)
			}
			at := func(n string) uint64 {
				if k := p.Globals[n]; k != nil {
					return k.Addr
				}
				return p.Locals["a.cpp"][n].Addr
			}
			for _, r := range patch.Redirects {
				got := reads(patch, r.To, r.ToSize)
				var want []string
				switch r.Name {
				case "_Z4stepi":
					want = []string{
						fmt.Sprintf("address %#x", at("_ZL5count")), fmt.Sprintf("pointer %#x", at("total")), "pointer 0x10",
						fmt.Sprintf("call %#x", at("_Z7outsidei")), fmt.Sprintf("call %#x", at("_ZL5inneri")),
					}
				case "_Z7guardedi":
					want = []string{fmt.Sprintf("call %#x", at("_Z7outsidei")), fmt.Sprintf("call %#x", libs+len("__cxa_begin_catch")<<8)}
				case "_Z5firstv":
					var text uint64
					if len(got) != 1 {
						t.Fatalf("first() reads %v", got)
					}
					fmt.Sscanf(got[0], "address %v", &text)
					if d := text - patch.DataAddr; d >= uint64(len(patch.Data)) || !strings.HasPrefix(string(patch.Data[d:]), "another first\x00") {
						t.Errorf("first() returns %#x, which isn't the new text", text)
					}
				}
				for _, w := range want {
					if !slices.Contains(got, w) {
						t.Errorf("%s: no %q in %q", r.Name, w, got)
					}
				}
			}
			var described []uint64
			records := patch.Data[patch.Unwind-patch.DataAddr:]
			for at := uint64(0); le.Uint32(records[at:]) != 0; at += 4 + uint64(le.Uint32(records[at:])) {
				if le.Uint32(records[at+4:]) != 0 {
					described = append(described, patch.Unwind+at+8+uint64(int32(le.Uint32(records[at+8:]))))
				}
			}
			for _, r := range patch.Redirects {
				if !slices.Contains(described, r.To) {
					t.Errorf("no unwind information for %s at %#x: %#x", r.Name, r.To, described)
				}
			}
		})
	}
}
