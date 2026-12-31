package image

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// source is a compiled file in the debug information of a program.
type source struct {
	at, size int64 // where its debug information is (ELF)
	path     string
	code     [][2]uint64
	parts    []string // other sources that it includes

	object string // macOS: what has the debug information, with its time
	made   int64
	read   bool
}

func within(code [][2]uint64, y Sym) bool {
	return y.Func && slices.ContainsFunc(code, func(r [2]uint64) bool { return y.Addr >= r[0] && y.Addr < r[1] })
}

// nameUnits finds the units' full paths: the symbol table has only base names,
// but in the same order as the debug information.
func (im *Image) nameUnits(e *elf.File) {
	im.sources, im.split = readSources(e)
	named := map[string][]*source{}
	for _, s := range im.sources {
		b := filepath.Base(s.path)
		named[b] = append(named[b], s)
	}
	units := map[string][]*unit{}
	for i := range im.units {
		u := &im.units[i]
		units[u.path] = append(units[u.path], u)
	}
	for base, us := range units {
		left := named[base]
		us = slices.DeleteFunc(us, func(u *unit) bool {
			i := slices.IndexFunc(left, func(s *source) bool {
				for _, y := range u.syms {
					if within(s.code, y) {
						return true
					}
				}
				return false
			})
			if i < 0 {
				return false
			}
			u.path, u.code = left[i].path, left[i].code
			left = slices.Delete(left, i, i+1)
			return true
		})
		if len(us) == len(left) {
			for i, u := range us {
				u.path, u.code = left[i].path, left[i].code
			}
		}
	}
}

// readSources reads only the start of each unit: the whole can be hundreds of megabytes.
func readSources(e *elf.File) (out []*source, split []string) {
	load := func(name string) []byte {
		if s := e.Section(name); s != nil {
			b, _ := s.Data()
			return b
		}
		return nil
	}
	info := e.Section(".debug_info")
	if info == nil {
		return nil, nil
	}
	var r io.ReaderAt = info
	if info.Flags&elf.SHF_COMPRESSED != 0 {
		r = readerAt(load(".debug_info"))
	}
	abbrev, line, ranges, str := load(".debug_abbrev"), load(".debug_line"), load(".debug_ranges"), load(".debug_str")
	more := map[string][]byte{}
	for _, n := range []string{".debug_addr", ".debug_line_str", ".debug_str_offsets", ".debug_rnglists"} {
		more[n] = load(n)
	}
	buf := make([]byte, 2048)
	for at := int64(0); ; {
		n, _ := r.ReadAt(buf, at)
		if n < 12 {
			return out, split
		}
		size := int64(e.ByteOrder.Uint32(buf)) + 4
		if size > 0xfffffff0 { // 64-bit DWARF
			return nil, nil
		}
		b := slices.Clone(buf[:min(int64(n), size)])
		e.ByteOrder.PutUint32(b, uint32(len(b)-4))
		if s, dwo := readSource(b, abbrev, line, ranges, str, more); dwo != "" {
			split = append(split, dwo)
		} else if s != nil {
			s.at, s.size = at, size
			out = append(out, s)
		}
		at += size
	}
}

func readSource(info, abbrev, line, ranges, str []byte, more map[string][]byte) (s *source, dwo string) {
	d, err := dwarf.New(abbrev, nil, nil, info, line, nil, ranges, str)
	if err != nil {
		return nil, ""
	}
	for n, b := range more {
		if err := d.AddSection(n, b); err != nil {
			return nil, ""
		}
	}
	c, err := d.Reader().Next()
	if err != nil || c == nil || c.Tag != dwarf.TagCompileUnit && c.Tag != dwarf.TagSkeletonUnit {
		return nil, ""
	}
	abs := func(path string) string { return absolute(c, path) }
	if dwo := splitOff(c); dwo != "" {
		return nil, dwo
	}
	path, _ := c.Val(dwarf.AttrName).(string)
	s = &source{path: abs(path)}
	s.code, _ = d.Ranges(c)
	if lines, err := d.LineReader(c); err == nil && lines != nil {
		for _, f := range lines.Files() {
			if f != nil && compdb.Dialect(f.Name) != "" && abs(f.Name) != s.path {
				s.parts = append(s.parts, abs(f.Name))
			}
		}
	}
	return s, ""
}

func absolute(unit *dwarf.Entry, path string) string {
	if !filepath.IsAbs(path) {
		dir, _ := unit.Val(dwarf.AttrCompDir).(string)
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

// splitOff returns the file that has the rest of a unit (-gsplit-dwarf), or "".
func splitOff(unit *dwarf.Entry) string {
	const gnu = dwarf.Attr(0x2130) // before DWARF 5
	for _, a := range []dwarf.Attr{dwarf.AttrDwoName, gnu} {
		if name, _ := unit.Val(a).(string); name != "" {
			return absolute(unit, name)
		}
	}
	return ""
}

// Splits reports whether the program has units that only name the file with
// their debug information.
func (im *Image) Splits() bool { return len(im.split) > 0 }

// Knows reports whether the program names a source file, or its object file,
// as something that it has.
func (im *Image) Knows(src, object string) bool {
	return im.Machine == 0 && !im.Named() || im.Describes(src) || slices.ContainsFunc(im.split, func(n string) bool { return slices.Contains(splitNames(object), n) })
}

// Mentions reports whether the program names a source file, or its object file. On
// macOS, only its symbols do.
func (im *Image) Mentions(src, object string) bool {
	if im.Machine == 0 {
		units, _ := im.Find(src)
		return len(units) > 0
	}
	return im.Knows(src, object)
}

func splitNames(object string) []string {
	return []string{object, strings.TrimSuffix(object, filepath.Ext(object)) + ".dwo"}
}

// Without returns the object files that the program surely wasn't linked from.
// debug says of each whether it has debug information, in a file of its own.
func (im *Image) Without(objects map[string]bool) map[string]bool {
	left, in, out := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, n := range im.split {
		left[n] = true
	}
	for o := range objects {
		for _, n := range splitNames(o) {
			if slices.Contains(im.split, n) {
				in[o] = true
				delete(left, n)
			}
		}
	}
	for o, debug := range objects {
		if in[o] {
			continue
		} else if debug && len(left) == 0 { // every unit is from one of the others
			out[o] = true
			continue
		}
		names := splitOf(o)
		out[o] = len(names) > 0 && !slices.ContainsFunc(names, func(n string) bool { hits, _ := pick(im.split, n); return len(hits) > 0 })
	}
	return out
}

// splitOf returns the files with the debug information of an object file.
func splitOf(object string) (out []string) {
	if obj.Regular(object) != nil {
		return nil
	}
	e, err := elf.Open(object)
	if err != nil {
		return nil
	}
	defer e.Close()
	d, err := e.DWARF()
	if err != nil {
		return nil
	}
	for r := d.Reader(); ; r.SkipChildren() {
		c, err := r.Next()
		if err != nil || c == nil {
			return out
		}
		if n := splitOff(c); n != "" {
			out = append(out, n)
		}
	}
}

// Shared reports whether another source file that the program describes includes
// this one.
func (im *Image) Shared(src string) bool {
	return slices.ContainsFunc(im.sources, func(s *source) bool {
		if s.object != "" && !s.read {
			var ok bool
			if s.parts, ok = im.partsOf(s); !ok {
				return true // nobody knows
			}
			s.read = true
		}
		hits, _ := pick(s.parts, src)
		return len(hits) > 0
	})
}

// partsOf reads the sources that one includes from its object file, if that is
// still the one that the program was linked from.
func (im *Image) partsOf(s *source) (parts []string, ok bool) {
	file, _, in := strings.Cut(s.object, ".a(")
	if in {
		file += ".a"
	}
	fi, err := os.Stat(file)
	program, perr := os.Stat(im.Path)
	if err != nil || perr != nil || fi.ModTime().After(program.ModTime()) || !in && fi.ModTime().Unix() != s.made {
		return nil, false
	}
	b, err := readObject(s.object)
	if err != nil {
		return nil, false
	}
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	load := func(name string) []byte {
		if s := m.Section(name); s != nil {
			b, _ := s.Data()
			return b
		}
		return nil
	}
	more := map[string][]byte{}
	for _, n := range []string{"addr", "line_str", "str_offs", "rnglists"} {
		more[".debug_"+strings.Replace(n, "offs", "offsets", 1)] = load("__debug_" + n)
	}
	is, _ := readSource(load("__debug_info"), load("__debug_abbrev"), load("__debug_line"), load("__debug_ranges"), load("__debug_str"), more)
	if is == nil {
		return nil, false
	}
	return is.parts, true
}

// Describes reports whether the program has debug information of a source file.
func (im *Image) Describes(src string) bool {
	is, err := os.Stat(src)
	return slices.ContainsFunc(im.sources, func(s *source) bool {
		if s.path == src || err != nil || filepath.Base(s.path) != filepath.Base(src) {
			return s.path == src
		}
		fi, err := os.Stat(s.path)
		return err == nil && os.SameFile(is, fi)
	})
}

type readerAt []byte

func (b readerAt) ReadAt(p []byte, at int64) (int, error) {
	if at >= int64(len(b)) {
		return 0, io.EOF
	}
	return copy(p, b[at:]), nil
}

// pick returns which of the paths may be src, and how many are another file of that name.
func pick(paths []string, src string) (hits []int, others int) {
	is, err := os.Stat(src)
	exact := false
	for i, p := range paths {
		if filepath.Base(p) != filepath.Base(src) {
			continue
		}
		fi, ferr := os.Stat(p)
		known := filepath.IsAbs(p) && ferr == nil
		switch {
		case p == src || known && err == nil && os.SameFile(is, fi):
			if !exact {
				exact, hits = true, nil
			}
			hits = append(hits, i)
		case known:
			others++
		case !exact:
			hits = append(hits, i)
		}
	}
	return hits, others
}

// Find returns the units that may be a source file: several if they can't be
// told apart, none if nothing local was kept. part is false only if the file
// surely isn't in the program.
func (im *Image) Find(src string) (units []int, part bool) {
	units, others := pick(im.paths(), src)
	if len(units) > 0 || !im.Named() && others == 0 {
		return units, true
	}
	var paths []string
	for _, s := range im.sources {
		paths = append(paths, s.path)
	}
	in, _ := pick(paths, src)
	return nil, len(in) > 0 || im.Splits()
}

// Traceless reports whether the program may be linked from an object file without
// a sign of it: Apple's linker doesn't mention one of which nothing is left, such
// as an empty one, or one with templates that others have too.
func (im *Image) Traceless(object string) bool {
	if im.Machine != 0 || !im.Named() {
		return false
	}
	is, err := os.Stat(object)
	if me, bad := os.Stat(im.Path); err == nil && bad == nil && os.SameFile(is, me) {
		return true // one command made it from the sources
	}
	o, err := obj.Open(object)
	return err == nil && !slices.ContainsFunc(o.Atoms, func(a *obj.Atom) bool {
		return slices.ContainsFunc(a.Names, func(n *obj.Sym) bool { return !n.Weak && (n.Global || a.Kind != obj.ROData) })
	})
}

func (im *Image) Called(name string) (units []int) {
	for i, u := range im.units {
		if filepath.Base(u.path) == name {
			units = append(units, i)
		}
	}
	return units
}

// Fits reports whether a unit of the program (-1 if not known) may have been
// linked from an object file, and how many symbols they share.
func (im *Image) Fits(object string, unit int) (n int, ok bool) {
	o, err := Open(object)
	if err != nil {
		return 0, false
	}
	for name, y := range o.Globals {
		if y.Weak {
			continue
		}
		p, ok := im.Globals[name]
		if !ok || o.sized && p.Size != y.Size || unit >= 0 && y.Func && !im.defines(unit, name, p) {
			return 0, false
		}
		n++
	}
	for _, u := range o.units {
		for name, y := range u.syms {
			if p, ok := im.syms(unit)[name]; unit >= 0 && (!ok || o.sized && p.Size != y.Size) {
				return 0, false
			}
			n++
		}
	}
	return n, true
}

func (im *Image) syms(unit int) map[string]Sym {
	if unit < 0 {
		return nil
	}
	return im.units[unit].syms
}

// Has reports whether the program has functions of an object file, and whether
// some of what the file doesn't export can't be found in it. locals is what was
// found, or nil. It is false for both if the file can't be read.
func (im *Image) Has(object string, locals map[string]Sym) (used, lost bool) {
	o, err := Open(object)
	if err != nil {
		return false, false
	}
	for name, y := range o.Globals {
		if _, ok := im.Globals[name]; ok && y.Func && !y.Weak {
			used = true
		}
	}
	for _, u := range o.units {
		for name, y := range u.syms {
			_, ok := locals[name]
			used = used || ok && y.Func
			lost = lost || locals == nil && !(y.Func && obj.IsStartup(name))
		}
	}
	return used, used && lost
}

// defines reports whether an exported function is from this unit, as far as is known.
func (im *Image) defines(unit int, name string, y Sym) bool {
	u := &im.units[unit]
	if len(u.code) > 0 {
		return within(u.code, y)
	}
	_, ok := u.syms[name]
	return ok || im.sized // macOS lists all functions of a file, Linux only the unexported ones
}

// Sources has only the names of files without debug information.
func (im *Image) Sources() []string {
	out := im.paths()
	for _, s := range im.sources {
		out = append(out, s.path)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
