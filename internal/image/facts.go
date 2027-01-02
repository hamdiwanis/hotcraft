package image

import (
	"bufio"
	"bytes"
	"debug/elf"
	"debug/macho"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Facts struct {
	Script    string // what runs it, if it starts with #!
	Foreign   string // the processor it is for, if that isn't this one
	Static    bool   // no library can be loaded into it
	Setuid    bool   // it runs as another user, and then without added libraries
	Stripped  bool   // it has no symbols
	Bare      bool   // it has no debug information
	Libraries []string
}

func Look(path string) (*Facts, error) {
	if err := obj.Regular(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil {
		return nil, fmt.Errorf("%s is not a program", path)
	}
	facts := &Facts{Setuid: fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0}
	switch {
	case string(magic[:2]) == "#!":
		line, _ := bufio.NewReader(io.NewSectionReader(f, 2, fi.Size())).ReadString('\n')
		words := strings.Fields(line)
		if len(words) == 0 {
			return nil, fmt.Errorf("%s doesn't say what runs it", path)
		}
		facts.Script = words[0]
		return facts, nil
	case string(magic) == elf.ELFMAG:
		return facts, facts.elf(f)
	case string(magic[:2]) == "MZ":
		return facts, facts.pe(path)
	case bytes.Equal(magic, []byte{0xca, 0xfe, 0xba, 0xbe}):
		facts.Foreign = "several processors"
		return facts, nil
	}
	return facts, facts.macho(f)
}

func static(e *elf.File) bool {
	return !slices.ContainsFunc(e.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_INTERP })
}

func (f *Facts) elf(r io.ReaderAt) error {
	e, err := elf.NewFile(r)
	if err != nil {
		return err
	}
	if own := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]; e.Machine != own {
		f.Foreign = e.Machine.String()
	}
	f.Static = static(e)
	f.Stripped = e.SectionByType(elf.SHT_SYMTAB) == nil
	f.Bare = e.Section(".debug_info") == nil && e.Section(".zdebug_info") == nil
	f.Libraries, err = e.ImportedLibraries()
	return err
}

func (f *Facts) macho(r io.ReaderAt) error {
	m, err := mac.NewFile(r)
	if err != nil {
		return err
	}
	if own := map[string]macho.Cpu{"amd64": macho.CpuAmd64, "arm64": macho.CpuArm64}[runtime.GOARCH]; m.Cpu != own {
		f.Foreign = m.Cpu.String()
	}
	f.Stripped, f.Bare = true, true
	if m.Symtab != nil {
		for _, s := range m.Symtab.Syms {
			switch {
			case s.Type == nSO:
				f.Bare, f.Stripped = false, false
			case s.Type&0xe0 == 0 && s.Type&0x0e == 0x0e && s.Name == "_main": // strip leaves some weak ones
				f.Stripped = false
			}
		}
	}
	f.Libraries, err = m.ImportedLibraries()
	return err
}
