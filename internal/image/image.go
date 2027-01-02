// Package image reads the symbols of the program being edited, including
// the ones it doesn't export: statics, by the source file they belong to.
package image

import (
	"cmp"
	"debug/elf"
	"debug/macho"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Sym struct {
	Addr uint64 // as linked; add the slide for the address in the process
	Size uint64
	TLS  bool
	Weak bool // other files may have it too
	Func bool

	Picks bool     // an ifunc: a function that picks the one to use, at startup
	Also  []string // other functions at its address: names for it, or the linker merged them
}

type Image struct {
	Path    string
	Machine elf.Machine // 0 on macOS
	Globals map[string]Sym
	Library Library
	Bare    bool     // it has no symbol table
	Makers  []string // the compilers of its files, if they say so (Linux)
	units   []unit
	sources []*source // with debug information
	mixed   bool      // macOS: some of its files have none, so nothing names them
	split   []string  // files with the debug information of other units
	sized   bool      // the symbols' sizes are exact
	// Slots has the names of the pointers to other libraries' functions and
	// variables, by address (Linux).
	Slots map[uint64]string
	// TPOff turns the address of a thread-local into its offset from the
	// thread pointer (Linux).
	TPOff     int64
	ExecStack bool // the program may run code on its stack
	Static    bool // it loads no libraries

	Text  []Part // its code
	Data  []Part // what has an initial value, without its bytes
	Entry uint64 // the C library's code that calls main (ELF)
	Loads bool   // it finds functions by name while it runs

	stacks  string
	windows *windows
	fixed   [2]uint64 // where it always is, or nothing (Linux)
}

// Code returns the program's bytes at an address, or fewer if it has none.
func (im *Image) Code(addr, n uint64) []byte {
	for _, s := range im.Text {
		if off := addr - s.Addr; addr >= s.Addr && off < uint64(len(s.Bytes)) {
			return s.Bytes[off:min(off+n, uint64(len(s.Bytes)))]
		}
	}
	return nil
}

type unit struct {
	path   string // a base name if the folder isn't known
	object string // macOS, Windows: the file it was linked from
	module int    // Windows: its number in the PDB
	made   int64  // macOS: when that was written, in seconds
	syms   map[string]Sym
	code   [][2]uint64 // where its functions are (on Linux only with debug information)
}

func Open(path string) (_ *Image, err error) {
	defer obj.Damaged(path, &err)
	im := empty(path)
	if err := obj.Regular(path); err != nil {
		return nil, err
	}
	magic := make([]byte, 4)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	_, err = f.Read(magic)
	f.Close()
	if err != nil {
		return nil, err
	}
	if string(magic) == "\x7fELF" {
		err = im.readELF()
	} else if string(magic[:2]) == "MZ" {
		err = im.readPE()
	} else {
		err = im.readMachO()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	im.share()
	return im, nil
}

func (im *Image) Listed() bool { return len(im.units) > 0 }

func (im *Image) Named() bool { return len(im.sources) > 0 && !im.mixed }

// Mixed reports whether nothing names some of its files, though others have names.
func (im *Image) Mixed() bool { return im.mixed }

// Locals returns the unexported symbols of a unit that Find returned.
func (im *Image) Locals(unit int) map[string]Sym { return im.units[unit].syms }

func (im *Image) paths() []string {
	var out []string
	for _, u := range im.units {
		out = append(out, u.path)
	}
	return out
}

func (im *Image) readELF() error {
	e, err := elf.Open(im.Path)
	if err != nil {
		return err
	}
	defer e.Close()
	im.Machine = e.Machine
	syms, err := e.Symbols()
	if err != nil {
		return fmt.Errorf("no symbol table (is the program stripped?): %w", err)
	}
	im.Makers = obj.Makers(e)
	im.ExecStack = !slices.ContainsFunc(e.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_GNU_STACK && p.Flags&elf.PF_X == 0 })
	if err := im.readSlots(e); err != nil {
		return err
	}
	im.Static = static(e)
	for _, p := range e.Progs {
		if p.Type == elf.PT_LOAD && e.Type == elf.ET_EXEC {
			im.fixed[0] = min(p.Vaddr, cmp.Or(im.fixed[0], p.Vaddr))
			im.fixed[1] = max(p.Vaddr+p.Memsz, im.fixed[1])
		}
		if p.Type == elf.PT_TLS {
			if al := max(p.Align, 1); e.Machine == elf.EM_AARCH64 {
				// The block comes after 16 bytes that belong to the C library.
				im.TPOff = int64(16 + (p.Vaddr-16)&(al-1))
			} else {
				// x86-64 puts the program's block right below the thread pointer.
				im.TPOff = -int64((p.Memsz + al - 1) / al * al)
			}
		}
	}
	im.sized, im.Entry = true, e.Entry
	for _, s := range e.Sections {
		part := Part{Name: s.Name, Addr: s.Addr, Size: s.Size}
		if s.Flags&elf.SHF_EXECINSTR != 0 && s.Type == elf.SHT_PROGBITS {
			if part.Bytes, err = s.Data(); err != nil {
				return err
			}
			im.Text = append(im.Text, part)
		} else if s.Flags&(elf.SHF_ALLOC|elf.SHF_TLS) == elf.SHF_ALLOC && slices.Contains([]elf.SectionType{elf.SHT_PROGBITS, elf.SHT_INIT_ARRAY, elf.SHT_FINI_ARRAY, elf.SHT_PREINIT_ARRAY}, s.Type) {
			im.Data = append(im.Data, part)
		}
	}
	if err := im.readDynamic(e); err != nil {
		return err
	}
	var cur *unit
	for _, s := range syms {
		s.Name = mangle.Plain(s.Name)
		im.named(s.Name)
		t := elf.ST_TYPE(s.Info)
		if t == elf.STT_FILE {
			if s.Name == "" {
				cur = nil
				continue
			}
			im.units = append(im.units, unit{path: filepath.Base(s.Name), syms: map[string]Sym{}})
			cur = &im.units[len(im.units)-1]
			continue
		}
		if s.Section == elf.SHN_UNDEF || s.Section >= elf.SHN_LORESERVE || t == elf.STT_SECTION || s.Name == "" || s.Name == "_TLS_MODULE_BASE_" || obj.Mapping(e.Machine, s.Name) {
			continue
		}
		v := Sym{Addr: s.Value, Size: s.Size, TLS: t == elf.STT_TLS, Weak: elf.ST_BIND(s.Info) == elf.STB_WEAK, Func: t == elf.STT_FUNC, Picks: t == elf.STT_GNU_IFUNC}
		vis := elf.ST_VISIBILITY(s.Other)
		switch {
		case elf.ST_BIND(s.Info) != elf.STB_LOCAL:
			im.Globals[s.Name] = v
		case cur == nil || vis == elf.STV_HIDDEN || vis == elf.STV_INTERNAL:
			// A hidden symbol: the program's files share it, but not with its
			// libraries. Linkers make it local. GNU ld lists them after a file
			// without a name, lld keeps the mark.
			if _, ok := im.Globals[s.Name]; !ok {
				im.Globals[s.Name] = v
			}
		default:
			cur.syms[s.Name] = v
		}
	}
	if e.Type != elf.ET_REL {
		im.nameUnits(e)
	}
	return nil
}

func (im *Image) readSlots(e *elf.File) error {
	im.Slots = map[uint64]string{}
	syms, _ := e.DynamicSymbols() // none if it's linked statically
	for _, s := range e.Sections {
		if s.Type != elf.SHT_RELA || s.Flags&elf.SHF_ALLOC == 0 {
			continue
		}
		b, err := s.Data()
		if err != nil {
			return err
		}
		for ; len(b) >= 24; b = b[24:] {
			if i := e.ByteOrder.Uint64(b[8:]) >> 32; i > 0 && i <= uint64(len(syms)) {
				im.Slots[e.ByteOrder.Uint64(b)] = syms[i-1].Name
			}
		}
	}
	return nil
}

// Debugger symbol types: they group a Mach-O file's symbols by source file.
const (
	nGSYM  = 0x20
	nFUN   = 0x24
	nSTSYM = 0x26
	nLCSYM = 0x28
	nSO    = 0x64
	nOSO   = 0x66
)

// merged matches the object files that the linker makes with -flto, and brief
// those that the compiler has it make in a temporary folder.
var (
	merged = regexp.MustCompile(`^ ?$|(^|[/._-])(thin)?lto\.o$`)
	brief  = regexp.MustCompile(`(^|/)cc-[0-9a-f]{6}\.o$`)
)

func (u *unit) merged() bool {
	if name, _, _ := strings.Cut(filepath.Base(u.path), "."); name != "cc" && brief.MatchString(u.object) { // else it's called after its source
		_, err := os.Stat(u.object)
		return err != nil
	}
	return merged.MatchString(u.object)
}

func (im *Image) readMachO() error {
	m, err := mac.Open(im.Path)
	if err != nil {
		return err
	}
	defer m.Close()
	if m.Symtab == nil {
		return fmt.Errorf("no symbol table (is the program stripped?)")
	}
	// Mach-O symbols have no size: each one reaches to the next.
	var addrs []uint64
	threads := map[uint8]bool{}
	for i, s := range m.Sections {
		threads[uint8(i+1)] = s.Flags&0xff == 0x13 // S_THREAD_LOCAL_VARIABLES
	}
	for _, s := range m.Symtab.Syms {
		if s.Type&0xe0 == 0 && s.Type&0x0e == 0x0e {
			addrs = append(addrs, s.Value)
		}
	}
	for _, s := range m.Sections {
		addrs = append(addrs, s.Addr+s.Size)
		part := Part{Name: s.Name, Addr: s.Addr, Size: s.Size}
		const instructions = 0x80000400 // S_ATTR_PURE_INSTRUCTIONS, S_ATTR_SOME_INSTRUCTIONS
		if s.Flags&instructions != 0 {
			if part.Bytes, err = s.Data(); err != nil {
				return err
			}
			im.Text = append(im.Text, part)
		} else if strings.HasPrefix(s.Seg, "__DATA") && s.Offset != 0 { // the others begin as zeros
			im.Data = append(im.Data, part)
		}
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i] < addrs[j] })
	size := func(a uint64) uint64 {
		i := sort.Search(len(addrs), func(i int) bool { return addrs[i] > a })
		if i == len(addrs) {
			return 0
		}
		return addrs[i] - a
	}
	var cur *unit
	var local []uint64
	data := map[string]bool{}
	dir := ""
	for _, s := range m.Symtab.Syms {
		im.named(s.Name)
		switch {
		case s.Type == nSO && s.Name == "":
			cur, dir = nil, ""
		case s.Type == nSO && s.Name[len(s.Name)-1] == '/':
			dir = s.Name
		case s.Type == nSO:
			p := s.Name
			if !filepath.IsAbs(p) {
				p = dir + p
			}
			im.units = append(im.units, unit{path: filepath.Clean(p), syms: map[string]Sym{}})
			cur = &im.units[len(im.units)-1]
		case s.Type == nOSO && cur != nil:
			cur.object, cur.made = s.Name, int64(s.Value)
		case s.Type == nGSYM:
			data[s.Name] = true
		case cur != nil && s.Name != "" && (s.Type == nFUN || s.Type == nSTSYM || s.Type == nLCSYM):
			y := Sym{Addr: s.Value, Size: size(s.Value), Func: s.Type == nFUN}
			if cur.syms[s.Name] = y; y.Func {
				cur.code = append(cur.code, [2]uint64{y.Addr, y.Addr + y.Size})
			}
		case s.Type&0xe0 == 0 && s.Type&0x0e == 0x0e:
			in := ""
			if s.Sect > 0 && int(s.Sect) <= len(m.Sections) {
				in = m.Sections[s.Sect-1].Name
			}
			v := Sym{Addr: s.Value, Size: size(s.Value), TLS: threads[s.Sect], Weak: s.Desc&0x80 != 0, Func: in == "__text"}
			if s.Type&1 != 0 || s.Type&0x10 != 0 { // external, or hidden
				im.Globals[s.Name] = v
				if strings.HasPrefix(in, "__objc_") { // the linker makes some of it
					data[s.Name] = true
				}
			} else if m.Type != macho.TypeObj && v.Func {
				local = append(local, v.Addr)
			} else if m.Type == macho.TypeObj && v.Func && !strings.HasPrefix(s.Name, "ltmp") {
				if len(im.units) == 0 {
					im.units = append(im.units, unit{syms: map[string]Sym{}})
				}
				im.units[0].syms[s.Name] = v
			}
			if s.Type&0x11 == 1 {
				im.Library.Names[s.Name] = true
			}
			if s.Type&0x11 == 1 && v.Weak { // a weak definition: one image's copy serves all
				im.Library.Exports[s.Name] = true
			}
		}
	}
	if m.Type != macho.TypeObj {
		if _, ok := im.Globals["_main"]; !ok && len(im.units) == 0 && m.Type == macho.TypeExec {
			return fmt.Errorf("no symbols (is the program stripped?)")
		}
		if slices.ContainsFunc(im.units, func(u unit) bool { return u.merged() }) {
			im.units = nil // the linker made that file from all of them
		}
		im.nameSources(local, data)
	}
	return nil
}

// nameSources takes the addresses of the local functions, and the names of the
// global variables that don't show that a file has no debug information.
func (im *Image) nameSources(local []uint64, data map[string]bool) {
	known := map[uint64]bool{}
	for i := range im.units {
		u := &im.units[i]
		for _, y := range u.syms {
			known[y.Addr] = true
		}
		im.sources = append(im.sources, &source{path: u.path, object: u.object, made: u.made, code: u.code})
	}
	for name, y := range im.Globals {
		if y.Func {
			local = append(local, y.Addr)
		} else if !data[name] && !known[y.Addr] {
			im.mixed = true
		}
	}
	for _, at := range local {
		im.mixed = im.mixed || !known[at] && len(im.Code(at, 1)) > 0
	}
}
