package obj

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/mac"
)

// Keep adds the debug information, from the bytes of the whole file. Without
// it, there are only line numbers.
func (f *File) Keep(b []byte) { f.raw = b }

// OpenDebug opens a file with its debug information.
func OpenDebug(path string) (*File, error) {
	f, err := Open(path)
	if err == nil {
		f.raw, err = os.ReadFile(path)
	}
	return f, err
}

// Debug returns the debug information. Every function has its own address in
// it: Addr of its atom.
func (f *File) Debug() (*dwarf.Data, error) {
	switch {
	case f.raw == nil && f.lines == nil:
		return nil, errors.New("no debug information")
	case f.raw == nil:
		return f.lines, nil
	case bytes.HasPrefix(f.raw, []byte("\x7fELF")):
		b, _, err := Spread(f.raw, func(i int, s *elf.Section) uint64 {
			if s.Flags&elf.SHF_EXECINSTR == 0 {
				return 0
			}
			return addressOf(i)
		})
		if err != nil {
			return nil, err
		}
		e, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return e.DWARF()
	case coff.Is(f.raw):
		return windowsDebug(f.raw)
	}
	m, err := mac.NewFile(bytes.NewReader(f.raw))
	if err != nil {
		return nil, err
	}
	if m.Section("__debug_info") == nil && f.lines != nil {
		return f.lines, nil // assembly code with only .loc
	}
	return m.DWARF()
}

// Line is a place in a source file.
type Line struct {
	File string
	N    int
}

func (l Line) String() string { return fmt.Sprintf("%s:%d", filepath.Base(l.File), l.N) }

// Lines returns which line begins at an address, even inside a statement: lldb stops there too.
func (f *File) Lines() (map[uint64]Line, error) {
	d, err := f.Debug()
	if err != nil {
		return nil, err
	}
	out := map[uint64]Line{}
	for i, h := range f.homes {
		lines, err := h.Lines()
		if err != nil {
			return nil, err
		}
		for at, l := range lines {
			out[at+uint64(i+1)*home] = l
		}
	}
	for r := d.Reader(); ; r.SkipChildren() {
		cu, err := r.Next()
		if err != nil || cu == nil {
			return out, err
		}
		lr, err := d.LineReader(cu)
		if err != nil {
			return nil, err
		}
		for e := (dwarf.LineEntry{}); lr != nil; {
			if err := lr.Next(&e); err == io.EOF {
				break
			} else if err != nil {
				return nil, err
			}
			if !e.EndSequence && e.Line != 0 && e.File != nil {
				out[e.Address] = Line{e.File.Name, e.Line}
			}
		}
	}
}

// addressOf returns the address that a section's code gets. In the file, all
// sections start at 0.
func addressOf(section int) uint64 { return uint64(section+1) << 32 }

// readLines gets the line numbers, which are a small part of the debug
// information.
func (f *File) readLines(b []byte) {
	if coff.Is(b) {
		if d, err := windowsDebug(b); err == nil {
			f.lines = d
		}
		return
	}
	line, names := lines(b)
	if line == nil {
		return
	}
	// A compile unit that has nothing but the line numbers.
	abbrev := []byte{1, 0x11, 0, 0x10, 0x17, 0, 0, 0}
	info := []byte{12, 0, 0, 0, 4, 0, 0, 0, 0, 0, 8, 1, 0, 0, 0, 0}
	if d, err := dwarf.New(abbrev, nil, nil, info, line, nil, nil, nil); err == nil && d.AddSection(".debug_line_str", names) == nil {
		f.lines = d
	}
}

func lines(b []byte) (line, names []byte) {
	if !bytes.HasPrefix(b, []byte("\x7fELF")) {
		m, err := mac.NewFile(bytes.NewReader(b))
		if err != nil {
			return nil, nil
		}
		if s := m.Section("__debug_line"); s != nil {
			line, _ = s.Data()
		}
		if s := m.Section("__debug_line_str"); s != nil {
			names, _ = s.Data()
		}
		return line, names
	}
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, nil
	}
	syms, _ := Symbols(e)
	for i, s := range e.Sections {
		switch s.Name {
		case ".debug_line_str":
			names, _ = s.Data()
		case ".debug_line":
			if line, err = s.Data(); err != nil {
				return nil, nil
			}
			line = bytes.Clone(line)
			for _, r := range e.Sections {
				if r.Type != elf.SHT_RELA || int(r.Info) != i {
					continue
				}
				d, _ := r.Data()
				for ; len(d) >= 24; d = d[24:] {
					at, info, add := le.Uint64(d), le.Uint64(d[8:]), le.Uint64(d[16:])
					n := info >> 32
					if n == 0 || n > uint64(len(syms)) || at+8 > uint64(len(line)) {
						continue
					}
					y := syms[n-1]
					switch t := uint32(info); {
					case e.Machine == elf.EM_X86_64 && t == uint32(elf.R_X86_64_64), e.Machine == elf.EM_AARCH64 && t == uint32(elf.R_AARCH64_ABS64):
						le.PutUint64(line[at:], y.Value+add+addressOf(int(y.Section)))
					case e.Machine == elf.EM_X86_64 && t == uint32(elf.R_X86_64_32), e.Machine == elf.EM_AARCH64 && t == uint32(elf.R_AARCH64_ABS32):
						le.PutUint32(line[at:], uint32(y.Value+add))
					}
				}
			}
		}
	}
	return line, names
}

// Refs describes what an atom refers to, by offset: a function or a variable
// by its name, a constant by its content.
func (f *File) Refs(a *Atom) map[uint64]string {
	out := map[uint64]string{}
	for _, r := range a.Relocs {
		var b bytes.Buffer
		w := &text{Writer: &b}
		f.target(w, a, r, r.Sym)
		out[r.Off] = strings.Join(append([]string{b.String()}, w.types...), " ")
	}
	return out
}

// Arm64 reports whether the code is for arm64.
func (f *File) Arm64() bool { return f.arm64 }

// Pad is the code that handles an exception from a part of a function.
type Pad struct {
	From, To, At uint64
	Catches      bool // it may stop the exception, and doesn't only clean up
}

// Pads reads a function's exception table.
func (f *File) Pads(a *Atom) ([]Pad, error) {
	all, _, err := f.table(a)
	return slices.DeleteFunc(all, func(p Pad) bool { return p.At == 0 }), err
}

// table also lists the parts that let exceptions through. An exception from
// anywhere else ends the program, if there is a table.
func (f *File) table(a *Atom) (out []Pad, is bool, err error) {
	bad := errors.New("an exception table that hotcraft can't read")
	if a.NoUnwind {
		return nil, true, bad
	}
	for _, fr := range f.Frames[a] {
		for _, r := range fr.FDE.Relocs {
			if r.Sym == nil || r.Sym.Atom == nil || !strings.Contains(r.Sym.Atom.Section, "gcc_except_tab") {
				continue
			}
			t, at := r.Sym.Atom.Data, r.Sym.Off+uint64(r.Add)
			if at >= uint64(len(t)) {
				return nil, true, bad
			}
			b := t[at:]
			num := func() (v uint64) {
				for n := 0; len(b) > 0; n += 7 {
					c := b[0]
					b = b[1:]
					if v |= uint64(c&0x7f) << n; c < 0x80 {
						break
					}
				}
				return v
			}
			if len(b) < 4 || b[0] != 0xff { // landing pads count from the function's start
				return nil, true, bad
			}
			types := b[1]
			if b = b[2:]; types != 0xff {
				num()
			}
			if len(b) == 0 || b[0] != 1 { // numbers of variable length
				return nil, true, bad
			}
			b = b[1:]
			n := num()
			if n > uint64(len(b)) {
				return nil, true, bad
			}
			b = b[:n]
			for len(b) > 0 {
				from, n, pad := num(), num(), num()
				catches := num() != 0
				if from+n > a.Size || pad >= a.Size {
					return nil, true, bad
				}
				out = append(out, Pad{from, from + n, pad, catches})
			}
			return out, true, nil
		}
	}
	return nil, false, nil
}

// Way is what happens to an exception that comes out of a call.
type Way uint8

const (
	Caught  Way = 1 << iota // perhaps
	Cleaned                 // it goes on to the caller's caller, after some work
	Passed
	Ends // it ends the program
	Unclear
)

// Ways lists the functions of its file that a function calls, with what
// happens to exceptions from them. A compiler leaves out what it needs for that
// if it knows that a function throws none.
func (f *File) Ways(a *Atom) map[string]Way {
	var out map[string]Way
	pads, is, err := f.table(a)
	for _, r := range a.Relocs {
		t := r.Sym.Atom
		if t == nil || t.Kind != Text || IsPart(t.Name()) || !a.direct(r) || r.at(r.Sym) != 0 {
			continue
		}
		w := Passed
		if err != nil {
			w = Unclear
		} else if is {
			w = Ends
			for _, p := range pads {
				if r.Off >= p.From && r.Off < p.To {
					switch {
					case p.At == 0:
						w = Passed
					case p.Catches:
						w = Caught
					default:
						w = Cleaned
					}
				}
			}
		}
		if out == nil {
			out = map[string]Way{}
		}
		out[t.Name()] |= w
	}
	return out
}
