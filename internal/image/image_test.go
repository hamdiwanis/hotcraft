package image

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// TestThreadPointer checks where a program's thread-locals are, seen from the
// thread pointer, for a block of 0x14 bytes.
func TestThreadPointer(t *testing.T) {
	for _, c := range []struct {
		cpu         elf.Machine
		addr, align uint64
		want        int64
	}{
		{elf.EM_X86_64, 0x4000, 4, -0x14},
		{elf.EM_X86_64, 0x4000, 16, -0x20},
		{elf.EM_AARCH64, 0x4000, 4, 16},
		{elf.EM_AARCH64, 0x4000, 16, 16},
		{elf.EM_AARCH64, 0x4000, 64, 64},
		{elf.EM_AARCH64, 0x4008, 64, 72},
	} {
		const segments, sections, symbols = 64, 64 + 56, 64 + 56 + 3*64
		file := struct {
			Header   elf.Header64
			TLS      elf.Prog64
			Sections [3]elf.Section64
			Symbols  [24]byte
			Names    [1]byte
		}{
			elf.Header64{
				Ident: [16]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
				Type:  uint16(elf.ET_DYN), Machine: uint16(c.cpu), Version: 1,
				Ehsize: 64, Phoff: segments, Phentsize: 56, Phnum: 1, Shoff: sections, Shentsize: 64, Shnum: 3, Shstrndx: 2,
			},
			elf.Prog64{Type: uint32(elf.PT_TLS), Vaddr: c.addr, Memsz: 0x14, Align: c.align},
			[3]elf.Section64{
				1: {Type: uint32(elf.SHT_SYMTAB), Link: 2, Entsize: 24, Off: symbols, Size: 24},
				2: {Type: uint32(elf.SHT_STRTAB), Off: symbols + 24, Size: 1},
			},
			[24]byte{}, [1]byte{},
		}
		path := filepath.Join(t.TempDir(), "app")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		binary.Write(f, binary.LittleEndian, file)
		f.Close()
		im, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if im.TPOff != c.want {
			t.Errorf("%v at %#x, aligned to %d: %d, want %d", c.cpu, c.addr, c.align, im.TPOff, c.want)
		}
	}
}
