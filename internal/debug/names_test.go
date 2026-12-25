package debug

import (
	"bytes"
	"debug/elf"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestNames(t *testing.T) {
	code := bytes.Repeat([]byte{0x90}, 5000)
	p := &link.Patch{CodeAddr: 0x7f0000001000, Code: code, Loaded: []*link.Loaded{{Pieces: []link.Piece{
		{Atom: &obj.Atom{Kind: obj.Text, Size: 16, Names: []*obj.Sym{{Name: "_Z5scalei"}}}, Addr: 0x7f0000001000},
		{Atom: &obj.Atom{Kind: obj.Data, Size: 4, Names: []*obj.Sym{{Name: "count"}}}, Addr: 0x7f0001000000},
		{Atom: &obj.Atom{Kind: obj.Text, Size: 8, Names: []*obj.Sym{{Name: "shift"}}}, Addr: 0x7f0000002300},
	}}}}
	for _, page := range []uint64{4096, 65536} {
		f, err := elf.NewFile(bytes.NewReader(Names(p, page)))
		if err != nil {
			t.Fatal(err)
		}
		text := f.Section(".text")
		if text.Addr != page || text.Offset != page || text.Size%page != 0 {
			t.Errorf("code at %#x, offset %#x, size %#x", text.Addr, text.Offset, text.Size)
		}
		if b, err := text.Data(); err != nil || !bytes.HasPrefix(b, code) {
			t.Errorf("other code: %v", err)
		}
		syms, err := f.Symbols()
		if err != nil || len(syms) != 2 || syms[0].Name != "_Z5scalei" || syms[0].Value != page || syms[1].Value != page+0x1300 || syms[1].Size != 8 {
			t.Errorf("%+v: %v", syms, err)
		}
	}
}
