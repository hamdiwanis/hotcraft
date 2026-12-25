package debug

import (
	"cmp"
	"debug/elf"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Function struct {
	Name       string
	Addr, Size uint64
}

// Functions lists what the code of a patch has.
func Functions(p *link.Patch) (out []Function) {
	for _, f := range p.Loaded {
		for _, a := range f.Pieces {
			if a.Kind == obj.Text && len(a.Names) > 0 {
				out = append(out, Function{symbol(a.Names[0]), a.Addr, a.Size})
			}
		}
	}
	return out
}

func symbol(s *obj.Sym) string { return cmp.Or(s.Raw, s.Name) }

// Names makes an ELF file with the code of a patch, at the offset page: for
// tools that find a function in the file its memory comes from.
func Names(p *link.Patch, page uint64) []byte {
	w := newWriter()
	w.body = append(w.body, make([]byte, page-headSize)...)
	code := make([]byte, (uint64(len(p.Code))+page-1)&^(page-1))
	copy(code, p.Code)
	text := w.section(".text", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_EXECINSTR, page, code)
	for _, f := range Functions(p) {
		w.symbol(f.Name, text, f.Addr-p.CodeAddr+page, f.Size, true, true)
	}
	return w.bytes()
}
