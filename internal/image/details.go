package image

import (
	"debug/dwarf"
	"debug/elf"
	"errors"
	"io"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Details reads the debug information of single units of an ELF program: the
// whole can be hundreds of megabytes.
type Details struct {
	im   *Image
	file *elf.File
	info io.ReaderAt
	rest map[string][]byte

	windows *details
}

func (im *Image) Details() (*Details, error) {
	if len(im.sources) == 0 {
		return nil, errors.New("no debug information")
	}
	if im.windows != nil {
		w, err := im.windows.details()
		return &Details{im: im, windows: w}, err
	}
	e, err := elf.Open(im.Path)
	if err != nil {
		return nil, err
	}
	d := &Details{im: im, file: e, rest: map[string][]byte{}}
	for _, n := range []string{".debug_abbrev", ".debug_str", ".debug_addr", ".debug_line_str", ".debug_str_offsets", ".debug_rnglists"} {
		if s := e.Section(n); s != nil {
			if d.rest[n], err = s.Data(); err != nil {
				e.Close()
				return nil, err
			}
		}
	}
	info := e.Section(".debug_info")
	if d.info = info; info.Flags&elf.SHF_COMPRESSED != 0 {
		b, err := info.Data()
		if err != nil {
			e.Close()
			return nil, err
		}
		d.info = readerAt(b)
	}
	return d, nil
}

func (d *Details) Close() {
	if d.windows != nil {
		d.windows.Close()
		return
	}
	d.file.Close()
}

// Of returns what a unit has, or nil if that isn't known, and the addresses that
// it refers to by number.
func (d *Details) Of(unit int) (out *dwarf.Data, addresses []byte, err error) {
	u := &d.im.units[unit]
	if w := d.windows; w != nil {
		defer obj.Damaged(d.im.windows.pdb, &err)
		symbols, lines, err := w.Of(u.module)
		if err != nil {
			return nil, nil, err
		}
		out, err := w.program.Unit(symbols, lines, d.im.windows.at, d.im.windows.names)
		return out, nil, err
	}
	var found *source
	for _, s := range d.im.sources {
		if s.path == u.path && slices.Equal(s.code, u.code) {
			if found != nil {
				return nil, nil, nil
			}
			found = s
		}
	}
	if found == nil {
		return nil, nil, nil
	}
	b := make([]byte, found.size)
	if _, err := d.info.ReadAt(b, found.at); err != nil && err != io.EOF {
		return nil, nil, err
	}
	out, err = dwarf.New(d.rest[".debug_abbrev"], nil, nil, b, nil, nil, nil, d.rest[".debug_str"])
	for _, n := range []string{".debug_addr", ".debug_line_str", ".debug_str_offsets", ".debug_rnglists"} {
		if err == nil {
			err = out.AddSection(n, d.rest[n])
		}
	}
	if err != nil {
		return nil, nil, err
	}
	c, err := out.Reader().Next()
	if err != nil || c == nil {
		return nil, nil, err
	}
	addresses = d.rest[".debug_addr"]
	if base, ok := c.Val(dwarf.AttrAddrBase).(int64); ok && base >= 8 && base <= int64(len(addresses)) {
		addresses = addresses[base-8:] // from the header of the unit's own
	}
	return out, addresses, err
}

// Quiet reports whether a program doesn't say what types it has.
func (im *Image) Quiet() bool { return im.Machine != 0 && len(im.sources) == 0 }

// Object returns the file that a unit was linked from, or "" if the program
// doesn't say (Linux).
func (im *Image) Object(unit int) string { return im.units[unit].object }

// Owners tells which unit a function is from, by address. The linker points the
// debug information of a copy that it left out to the one that it took, so
// those that several units claim have none.
func (im *Image) Owners() map[uint64]int {
	of := map[uint64]int{}
	for i, u := range im.units {
		for _, r := range u.code {
			if o, ok := of[r[0]]; ok && o != i {
				of[r[0]] = -1
			} else {
				of[r[0]] = i
			}
		}
	}
	return of
}

// Holds reports whether a number may be the address of something in a program
// that is always loaded at the same place.
func (im *Image) Holds(addr uint64) bool { return addr >= im.fixed[0] && addr < im.fixed[1] }

// Variables returns the names of the variables by address, and those of the
// thread-local ones.
func (im *Image) Variables() (names map[uint64]string, threads []string) {
	names = im.Names()
	add := func(syms map[string]Sym) {
		for n, y := range syms {
			if y.TLS {
				threads = append(threads, n)
			}
		}
	}
	add(im.Globals)
	for _, u := range im.units {
		add(u.syms)
	}
	return names, threads
}
