package image

import (
	"cmp"
	"debug/elf"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/codeview"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/pdb"
)

// windows is what only a program of Windows has.
type windows struct {
	pdb    string
	base   uint64
	starts []uint64 // the sections
	sizes  []uint64
	thread uint64            // where the initial values of thread-locals are
	names  map[uint64]string // of what other files can use
}

// at turns a place in a section into an address.
func (w *windows) at(section uint16, off uint32) (uint64, bool) {
	i := int(section) - 1
	if i < 0 || i >= len(w.starts) || uint64(off) >= w.sizes[i] {
		return 0, false
	}
	return w.starts[i] + uint64(off), true
}

// share tells the PDB which modules the thread-locals are from.
func (w *windows) share(p *pdb.File) {
	for _, t := range p.Threads {
		for i, start := range w.starts {
			if at := w.thread + uint64(t.Off); at >= start && at-start < w.sizes[i] {
				p.Add(uint16(i+1), uint32(at-start), t.Symbol)
			}
		}
	}
}

// directories of a program.
const (
	dirExports = 0
	dirImports = 1
	dirDebug   = 6
	dirThreads = 9
)

// loaded is a program's file with the memory that its tables point to.
type loaded struct {
	*pe.File
	head     *pe.OptionalHeader64
	contents [][]byte
}

func load(path string) (*loaded, error) {
	p, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	l := &loaded{File: p}
	var ok bool
	if l.head, ok = p.OptionalHeader.(*pe.OptionalHeader64); !ok {
		p.Close()
		return nil, errors.New("only 64-bit programs of Windows can be read")
	}
	for _, s := range p.Sections {
		var b []byte
		if s.Size > 0 {
			if b, err = s.Data(); err != nil {
				p.Close()
				return nil, err
			}
		}
		l.contents = append(l.contents, b)
	}
	return l, nil
}

// bytes returns what is at a distance from the start of the program, up to the end of its section.
func (l *loaded) bytes(rva uint32) []byte {
	for i, s := range l.Sections {
		if off := rva - s.VirtualAddress; rva >= s.VirtualAddress && uint64(off) < uint64(len(l.contents[i])) {
			return l.contents[i][off:]
		}
	}
	return nil
}

func (l *loaded) directory(n int) []byte {
	if d := l.head.DataDirectory[n]; d.Size > 0 {
		b := l.bytes(d.VirtualAddress)
		return b[:min(int(d.Size), len(b))]
	}
	return nil
}

func text(b []byte) string {
	s, _, _ := strings.Cut(string(b[:min(len(b), 4096)]), "\x00")
	return s
}

// information returns the name of the PDB and what identifies it.
func (l *loaded) information() (path string, id [16]byte) {
	const entry, codeView = 28, 2
	for b := l.directory(dirDebug); len(b) >= entry; b = b[entry:] {
		if binary.LittleEndian.Uint32(b[12:]) != codeView {
			continue
		}
		if d := l.bytes(binary.LittleEndian.Uint32(b[20:])); len(d) > 24 && string(d[:4]) == "RSDS" {
			copy(id[:], d[4:20])
			return text(d[24:]), id
		}
	}
	return "", id
}

// imports lists what the program uses of each library, with the places for the addresses.
func (l *loaded) imports(each func(library, name string, slot uint64)) {
	const entry, byNumber = 20, 1 << 63
	le := binary.LittleEndian
	for b := l.directory(dirImports); len(b) >= entry; b = b[entry:] {
		library := text(l.bytes(le.Uint32(b[12:])))
		if library == "" {
			return
		}
		slot := le.Uint32(b[16:])
		names := l.bytes(cmp.Or(le.Uint32(b), slot))
		if each(library, "", 0); len(names) < 8 {
			continue
		}
		for ; len(names) >= 8 && le.Uint64(names) != 0; names, slot = names[8:], slot+8 {
			if n := le.Uint64(names); n&byNumber == 0 {
				if b := l.bytes(uint32(n)); len(b) > 2 {
					each(library, text(b[2:]), l.head.ImageBase+uint64(slot))
				}
			}
		}
	}
}

func (l *loaded) exports() (out []string) {
	le := binary.LittleEndian
	b := l.directory(dirExports)
	if len(b) < 40 {
		return nil
	}
	names := l.bytes(le.Uint32(b[32:]))
	for range le.Uint32(b[24:]) {
		if len(names) < 4 {
			break
		}
		out, names = append(out, text(l.bytes(le.Uint32(names)))), names[4:]
	}
	return out
}

func (im *Image) readPE() error {
	l, err := load(im.Path)
	if err != nil {
		return err
	}
	defer l.Close()
	im.Machine = map[uint16]elf.Machine{pe.IMAGE_FILE_MACHINE_AMD64: elf.EM_X86_64, pe.IMAGE_FILE_MACHINE_ARM64: elf.EM_AARCH64}[l.Machine]
	if im.Machine == 0 {
		return errors.New("it is for another processor")
	}
	base := l.head.ImageBase
	w := &windows{base: base, names: map[uint64]string{}}
	im.windows, im.Entry = w, base+uint64(l.head.AddressOfEntryPoint)
	if l.head.DllCharacteristics&pe.IMAGE_DLLCHARACTERISTICS_DYNAMIC_BASE == 0 {
		im.fixed = [2]uint64{base, base + uint64(l.head.SizeOfImage)}
	}
	for i, s := range l.Sections {
		w.starts, w.sizes = append(w.starts, base+uint64(s.VirtualAddress)), append(w.sizes, uint64(max(s.VirtualSize, s.Size)))
		part := Part{Name: s.Name, Addr: w.starts[i], Size: uint64(s.VirtualSize)}
		if s.Characteristics&pe.IMAGE_SCN_CNT_CODE != 0 {
			part.Bytes = l.contents[i][:min(len(l.contents[i]), int(s.VirtualSize))]
			im.Text = append(im.Text, part)
		} else if s.Characteristics&pe.IMAGE_SCN_CNT_INITIALIZED_DATA != 0 {
			part.Size = uint64(min(s.Size, s.VirtualSize))
			im.Data = append(im.Data, part)
		}
	}
	if t := l.directory(dirThreads); len(t) >= 8 {
		w.thread = binary.LittleEndian.Uint64(t)
	}
	im.Slots = map[uint64]string{}
	l.imports(func(_, name string, slot uint64) {
		if name != "" {
			im.Slots[slot], im.Library.Slots[name] = name, slot
		}
	})
	for _, n := range l.exports() {
		im.Library.Names[n] = true
	}
	return im.readPDB(l.information())
}

// readPDB finds and reads the file with the names of what is in the program.
func (im *Image) readPDB(path string, id [16]byte) error {
	if path == "" {
		return errors.New("the program doesn't name a PDB (is it linked with /DEBUG?)")
	}
	var p *pdb.File
	var err error
	// The linker writes where it made it. Since then, both may have moved.
	base := path[strings.LastIndexAny(path, `/\`)+1:]
	for _, path := range []string{path, filepath.Join(filepath.Dir(im.Path), base)} {
		if p, err = pdb.Open(path); err != nil {
			continue
		}
		if p.ID == id {
			im.windows.pdb = path
			break
		}
		p.Close()
		p, err = nil, fmt.Errorf("%s is of another build", path)
	}
	if err != nil {
		return fmt.Errorf("no debug information: %w", err)
	}
	defer p.Close()
	w := im.windows
	all, other, err := p.Types()
	if err != nil {
		return err
	}
	program, err := codeview.NewProgram(all, other, p.Strings)
	if err != nil {
		return err
	}
	w.share(p)
	var addrs []uint64
	threads := map[uint64]bool{}
	for _, s := range p.Publics {
		if at, ok := w.at(s.Section, s.Off); ok {
			im.Globals[s.Name] = Sym{Addr: at, Func: s.Func}
			if old, ok := w.names[at]; !ok || s.Name < old {
				w.names[at] = s.Name
			}
			addrs = append(addrs, at)
		}
	}
	sizes := map[uint64]uint64{}
	for i := range p.Modules {
		symbols, lines, err := p.Of(i)
		if err != nil {
			return err
		}
		list, file, err := program.Symbols(symbols)
		if err != nil {
			return fmt.Errorf("%s: %w", p.Modules[i].Name, err)
		}
		if len(list) == 0 {
			continue
		}
		u := unit{path: file, object: p.Modules[i].Name, module: i, syms: map[string]Sym{}}
		s := &source{path: file}
		for _, f := range program.Files(lines) {
			if f == file || decl.Dialect(f) == "" {
				continue
			}
			if file == "" && sameBase(f, u.object) { // from a library that doesn't say how it was made
				u.path, s.path, file = f, f, f
				continue
			}
			s.parts = append(s.parts, f)
		}
		names := codeview.Unique(list)
		for i, y := range list {
			at, ok := w.at(y.Section, y.Off)
			if y.Thread {
				at, ok = w.thread+uint64(y.Off), true
			}
			if !ok {
				continue
			}
			addrs = append(addrs, at)
			if y.Func {
				sizes[at] = uint64(y.Size)
				u.code = append(u.code, [2]uint64{at, at + uint64(y.Size)})
			}
			threads[at] = threads[at] || y.Thread
			if !y.Global {
				u.syms[names[i]] = Sym{Addr: at, Size: uint64(y.Size), Func: y.Func, TLS: y.Thread}
			}
		}
		s.code = u.code
		im.units, im.sources = append(im.units, u), append(im.sources, s)
	}
	for i, at := range w.starts {
		addrs = append(addrs, at+w.sizes[i])
	}
	slices.Sort(addrs)
	finish := func(syms map[string]Sym) {
		for n, y := range syms {
			if y.Size = sizes[y.Addr]; y.Size == 0 { // a variable reaches to the next one
				if i := sort.Search(len(addrs), func(i int) bool { return addrs[i] > y.Addr }); i < len(addrs) {
					y.Size = addrs[i] - y.Addr
				}
			}
			if threads[y.Addr] {
				y.TLS = true
				y.Addr -= w.thread
			}
			syms[n] = y
		}
	}
	finish(im.Globals)
	for _, u := range im.units {
		finish(u.syms)
	}
	return nil
}

// sameBase reports whether a source may be that of an object file.
func sameBase(source, object string) bool {
	base := func(s string) string {
		s = s[strings.LastIndexAny(s, `/\`)+1:]
		s, _, _ = strings.Cut(s, ".")
		return strings.ToLower(s)
	}
	return base(source) == base(object)
}

func (f *Facts) pe(path string) error {
	l, err := load(path)
	if err != nil {
		return err
	}
	defer l.Close()
	if l.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		f.Foreign = map[uint16]string{pe.IMAGE_FILE_MACHINE_ARM64: "arm64"}[l.Machine]
		f.Foreign = cmp.Or(f.Foreign, "another processor")
	}
	name, _ := l.information()
	f.Stripped, f.Bare = name == "", name == ""
	l.imports(func(library, name string, _ uint64) {
		if name == "" && !slices.Contains(f.Libraries, library) {
			f.Libraries = append(f.Libraries, library)
		}
	})
	return nil
}

func (p *Parts) readPE(l *loaded) {
	base := l.head.ImageBase
	for i, s := range l.Sections {
		part := Part{Name: s.Name, Addr: base + uint64(s.VirtualAddress), Size: uint64(s.VirtualSize)}
		prot := 0
		for f, bit := range map[uint32]int{pe.IMAGE_SCN_MEM_READ: Read, pe.IMAGE_SCN_MEM_WRITE: Write, pe.IMAGE_SCN_MEM_EXECUTE: Exec} {
			if s.Characteristics&f != 0 {
				prot |= bit
			}
		}
		p.segments = append(p.segments, segment{part, prot})
		switch {
		case s.Characteristics&pe.IMAGE_SCN_CNT_CODE != 0:
			part.Bytes = l.contents[i][:min(len(l.contents[i]), int(s.VirtualSize))]
			p.Code = append(p.Code, part)
		case prot&Write != 0 && s.Size > 0:
			part.Size = uint64(min(s.Size, s.VirtualSize))
			p.Data = append(p.Data, part)
		}
	}
	l.imports(func(_, name string, _ uint64) {
		if name != "" {
			p.Imports[name] = true
		}
	})
	for _, n := range l.exports() {
		p.Exports[n] = true
	}
}

// details are those of a program of Windows.
type details struct {
	*pdb.File
	program *codeview.Program
}

func (w *windows) details() (*details, error) {
	p, err := pdb.Open(w.pdb)
	if err != nil {
		return nil, err
	}
	w.share(p)
	all, other, err := p.Types()
	if err != nil {
		p.Close()
		return nil, err
	}
	program, err := codeview.NewProgram(all, other, p.Strings)
	if err != nil {
		p.Close()
		return nil, err
	}
	return &details{p, program}, nil
}

// Base is where a program of Windows wants to begin.
func (im *Image) Base() uint64 {
	if im.windows == nil {
		return 0
	}
	return im.windows.base
}
