package layout

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/codeview"
	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/shared"
)

// Places finds the functions of an object file in the sources, and those that
// the compiler copied into each of them. The keys are their symbols.
func Places(path string) (places map[string]obj.Place, inlined map[string][]obj.Place, err error) {
	places, inlined, err = readPlaces(path)
	return shared.Keys(places), shared.Keys(inlined), err
}

func readPlaces(path string) (places map[string]obj.Place, inlined map[string][]obj.Place, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	d, names, err := functions(b)
	if err != nil {
		return nil, nil, err
	}
	places, inlined = map[string]obj.Place{}, map[string][]obj.Place{}
	var open [][]string // for each entry that this one is in, its function
	var all []*dwarf.LineFile
	var unit *dwarf.Entry
	var opening map[uint64]obj.Place
	known := map[dwarf.Offset]fit{}
	r := d.Reader()
	for {
		e, err := r.Next()
		if e == nil || err != nil {
			return places, inlined, err
		}
		if e.Tag == 0 {
			open = open[:max(0, len(open)-1)]
			continue
		}
		var around []string
		if n := len(open); n > 0 && e.Tag != dwarf.TagSubprogram {
			around = open[n-1]
		} else if r, err := d.Ranges(e); err == nil && len(r) > 0 {
			around = names[r[0][0]] // a function in two parts has no other address
		}
		if e.Children {
			open = append(open, around)
		}
		switch e.Tag {
		case dwarf.TagCompileUnit:
			unit, all, opening = e, files(d, e), nil
		case dwarf.TagSubprogram:
			pc, ok := e.Val(dwarf.AttrLowpc).(uint64)
			if !ok || names[pc] == nil {
				continue
			}
			p, ok := place(d, e, all)
			if n, _ := e.Val(dwarf.AttrName).(string); !ok && strings.HasPrefix(n, "operator()") {
				if opening == nil {
					opening = openings(d, unit, names)
				}
				p, ok = opening[pc]
			}
			if ok {
				p.Number, p.Single = result(d, e, known)
				for _, n := range names[pc] {
					places[n] = p
				}
			}
		case dwarf.TagInlinedSubroutine:
			if p, ok := place(d, e, all); ok {
				p.Number, p.Single = result(d, e, known)
				for _, n := range around {
					if !slices.Contains(inlined[n], p) {
						inlined[n] = append(inlined[n], p)
					}
				}
			}
		}
	}
}

type fit struct{ number, single bool }

// result reports whether a function has no result or one that can't be an address, and
// whether that fits into one register.
func result(d *dwarf.Data, e *dwarf.Entry, known map[dwarf.Offset]fit) (number, single bool) {
	for ; e != nil; e = origin(d, e) {
		if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok {
			k, ok := known[at]
			if !ok {
				k = fits(d, at)
				known[at] = k
			}
			return k.number, k.single
		}
	}
	return true, true
}

func fits(d *dwarf.Data, at dwarf.Offset) fit {
	const float, boolean = 4, 2
	r := d.Reader()
	for range 20 {
		r.Seek(at)
		e, err := r.Next()
		if err != nil || e == nil {
			return fit{}
		}
		size, sized := e.Val(dwarf.AttrByteSize).(int64)
		code, _ := e.Val(dwarf.AttrEncoding).(int64)
		register := sized && size > 0 && size <= 8
		switch e.Tag {
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType:
			if at, _ = e.Val(dwarf.AttrType).(dwarf.Offset); at == 0 {
				return fit{e.Tag != dwarf.TagTypedef, true}
			}
			continue
		case dwarf.TagBaseType:
			return fit{code == float || code == boolean || register && size < 8, register}
		case dwarf.TagEnumerationType:
			return fit{register && size < 8, register}
		case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType:
			return fit{false, true}
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			return fit{false, register}
		}
		return fit{}
	}
	return fit{}
}

// files returns the files that a unit's entries refer to by number.
func files(d *dwarf.Data, unit *dwarf.Entry) []*dwarf.LineFile {
	r := lines(d, unit)
	if r == nil {
		return nil
	}
	out := r.Files()
	// debug/dwarf puts the build's directory before the absolute name that clang
	// writes for a source outside of it.
	if n, _ := unit.Val(dwarf.AttrName).(string); filepath.IsAbs(n) && len(out) > 0 && out[0] != nil {
		out[0].Name = n
	}
	return out
}

// place looks at a function's entry, and at those that it refers to for what
// it doesn't say itself. The compiler's own functions, such as a destructor
// that nobody wrote, have no place.
func place(d *dwarf.Data, e *dwarf.Entry, files []*dwarf.LineFile) (obj.Place, bool) {
	file, line := int64(-1), int64(0) // clang calls the source itself file 0
	for range 4 {
		if own, _ := e.Val(dwarf.AttrArtificial).(bool); own {
			return obj.Place{}, false
		}
		if v, ok := e.Val(dwarf.AttrDeclFile).(int64); ok && file < 0 {
			file = v
		}
		if v, ok := e.Val(dwarf.AttrDeclLine).(int64); ok && line == 0 {
			line = v
		}
		at, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
		if !ok {
			at, ok = e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset)
		}
		if !ok {
			break
		}
		r := d.Reader()
		r.Seek(at)
		next, err := r.Next()
		if err != nil || next == nil {
			break
		}
		e = next
	}
	if line == 0 || file < 0 || file >= int64(len(files)) || files[file] == nil {
		return obj.Place{}, false
	}
	return obj.Place{File: files[file].Name, Line: int(line)}, true
}

// lines returns the line table of a unit, or nil, with full file names. clang
// names headers relative to the folder that it ran in.
func lines(d *dwarf.Data, unit *dwarf.Entry) *dwarf.LineReader {
	r, err := d.LineReader(unit)
	if r == nil || err != nil {
		return nil
	}
	dir, _ := unit.Val(dwarf.AttrCompDir).(string)
	for _, f := range r.Files() {
		if f != nil && !filepath.IsAbs(f.Name) {
			f.Name = filepath.Join(dir, f.Name)
		} else if f != nil {
			f.Name = filepath.Clean(f.Name)
		}
	}
	return r
}

// openings returns the first line of each function. gcc says nowhere else where
// the body of a lambda is.
func openings(d *dwarf.Data, unit *dwarf.Entry, names map[uint64][]string) map[uint64]obj.Place {
	out := map[uint64]obj.Place{}
	r := lines(d, unit)
	if r == nil {
		return out
	}
	for {
		var l dwarf.LineEntry
		if r.Next(&l) != nil {
			return out
		}
		if _, ok := out[l.Address]; !ok && names[l.Address] != nil && l.File != nil {
			out[l.Address] = obj.Place{File: l.File.Name, Line: l.Line}
		}
	}
}

func functions(object []byte) (*dwarf.Data, map[uint64][]string, error) {
	if bytes.HasPrefix(object, []byte(elf.ELFMAG)) {
		return elfFunctions(object)
	}
	if coff.Is(object) {
		o, err := coff.Read(object)
		if err != nil {
			return nil, nil, err
		}
		i, err := codeview.Object(o)
		if err == nil && i.Data == nil {
			err = errors.New("no debug information")
		}
		if err != nil {
			return nil, nil, err
		}
		return i.Data, i.Names, nil
	}
	return machoFunctions(object)
}

// elfFunctions reads the debug information of an object file in which every
// function has a section of its own. All of them start at address 0. To tell
// them apart, section n is moved to n<<32 first.
func elfFunctions(b []byte) (*dwarf.Data, map[uint64][]string, error) {
	code := map[int]bool{}
	b, syms, err := obj.Spread(b, func(i int, s *elf.Section) uint64 {
		if code[i] = s.Flags&elf.SHF_EXECINSTR != 0; !code[i] {
			return 0
		}
		return uint64(i) << 32
	})
	if err != nil {
		return nil, nil, err
	}
	names := map[uint64][]string{}
	for _, s := range syms {
		if at := uint64(s.Section)<<32 + s.Value; code[int(s.Section)] && elf.ST_TYPE(s.Info) == elf.STT_FUNC {
			names[at] = append(names[at], mangle.Plain(s.Name))
		}
	}
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	d, err := e.DWARF()
	return d, names, err
}

func machoFunctions(b []byte) (*dwarf.Data, map[uint64][]string, error) {
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	names := map[uint64][]string{}
	if m.Symtab != nil {
		for _, s := range m.Symtab.Syms {
			if s.Type&0xe0 == 0 && s.Type&0x0e == 0x0e && !strings.HasPrefix(s.Name, "l") {
				names[s.Value] = append(names[s.Value], s.Name)
			}
		}
	}
	d, err := m.DWARF()
	return d, names, err
}
