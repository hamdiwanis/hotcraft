package obj

import (
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/codeview"
	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/shared"
	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// unused are sections that a program doesn't have, or only for the linker.
var unused = regexp.MustCompile(`^\.(debug|drectve|chks64|voltbl|gfids|giats|gljmp|gehcont|llvm|rtc)`)

// numberedByCompiler matches the names of texts, of numbers in memory, of what an exception
// needs, and of places in functions. What they are called says what is in them, or nothing.
var numberedByCompiler = regexp.MustCompile(`^(\$|\?\?_C@|__unnamed_\d+$|__(real|[xyz]mm|mask)@)`)

// tryPart matches what Microsoft's compiler makes of a catch block and of what runs when an exception passes.
var tryPart = regexp.MustCompile(`^\?(catch|dtor|filt|fin)\$`)

// readCOFF splits each section into atoms at its symbols, unless it is one that
// the linker takes as a whole.
func (f *File) readCOFF(b []byte) error {
	o, err := coff.Read(b)
	if err != nil {
		return err
	}
	if o.Machine == coff.ARM64 {
		return fmt.Errorf("object files of Windows on ARM can't be read yet")
	}
	f.COFF = true
	type cut struct {
		at   uint64
		atom *Atom
	}
	pieces := make([][]cut, len(o.Sections))
	find := func(section int, off uint64) (*Atom, uint64) {
		cs := pieces[section]
		i := sort.Search(len(cs), func(i int) bool { return cs[i].at > off }) - 1
		if i < 0 {
			return nil, 0
		}
		return cs[i].atom, off - cs[i].at
	}
	starts := make([][]uint64, len(o.Sections))
	for _, s := range o.Symbols {
		if s == nil || s.Section < 1 || s.Whole || s.Class != coff.External && s.Class != coff.Static {
			continue
		}
		const function = 0x20
		if p := o.Sections[s.Section-1]; p.Flags&coff.Code != 0 && (s.Type != function || strings.HasPrefix(s.Name, "__catch$")) && p.Key != s {
			continue // a place in a function
		}
		starts[s.Section-1] = append(starts[s.Section-1], uint64(s.Value))
	}
	for _, p := range o.Sections { // clang gives what says how to leave a function no name
		for _, r := range p.Relocs {
			if s := o.Symbols[r.Symbol]; r.Type == coff.Addr32NB && s.Section > 0 && strings.HasPrefix(o.Sections[s.Section-1].Name, ".xdata") && int(r.Off)+4 <= len(p.Data) {
				starts[s.Section-1] = append(starts[s.Section-1], uint64(s.Value+le.Uint32(p.Data[r.Off:])))
			}
		}
	}
	tables := map[*Atom]bool{}
	for i, p := range o.Sections {
		if unused.MatchString(p.Name) || p.Flags&(coff.Remove|coff.Info) != 0 || p.Size == 0 {
			continue
		}
		group := ""
		if p.Key != nil {
			group = p.Key.Name
		}
		at := []uint64{0}
		for _, s := range starts[i] {
			if p.Key == nil && s < uint64(p.Size) {
				at = append(at, s)
			}
		}
		slices.Sort(at)
		at = slices.Compact(at)
		for j, from := range at {
			end := uint64(p.Size)
			if j+1 < len(at) {
				end = at[j+1]
			}
			a := &Atom{Section: p.Name, Kind: coffKind(p), Align: p.Align(), Size: end - from, Group: group, Addr: uint64(i+1)<<32 | from}
			for a.Align > 1 && from%a.Align != 0 {
				a.Align /= 2
			}
			if p.Data != nil {
				a.Data = bytes.Clone(p.Data[from:end])
			}
			if len(at) > 1 {
				a.at = func(off uint64) (*Atom, uint64) { return find(i, from+off) }
			}
			pieces[i] = append(pieces[i], cut{from, a})
			if tables[a] = strings.HasPrefix(p.Name, ".pdata"); !tables[a] {
				f.Atoms = append(f.Atoms, a)
			}
		}
	}
	refs := make([]*Sym, len(o.Symbols))
	for i, s := range o.Symbols {
		if s == nil {
			continue
		}
		n := &Sym{Name: shared.String(s.Name), Global: s.Class == coff.External || s.Class == coff.WeakExternal}
		refs[i] = n
		switch {
		case s.Section == 0 && s.Class == coff.External && s.Value > 0: // the linker finds a place for it
			a := &Atom{Section: Tentative, Kind: BSS, Align: min(alignment(uint64(s.Value)), 16), Size: uint64(s.Value), Names: []*Sym{n}}
			n.Atom = a
			f.Atoms, f.Defs[n.Name] = append(f.Atoms, a), n
			continue
		case s.Section < 1:
			continue
		}
		p := o.Sections[s.Section-1]
		n.Atom, n.Off = find(s.Section-1, uint64(s.Value))
		if n.Atom == nil {
			n.Name = ""
			continue
		}
		const any, last = 2, 6
		n.Weak = n.Global && p.Selection >= any && p.Selection <= last
		if s.Whole {
			n.Name, n.Start = "", true
			continue
		}
		if numberedByCompiler.MatchString(n.Name) || s.Class != coff.External && s.Class != coff.Static || handling.MatchString(n.Name) && n.Off > 0 || tables[n.Atom] {
			if strings.HasPrefix(n.Name, "$SG") && n.Off == 0 {
				n.Atom.trimText()
			}
			n.Name = ""
			continue
		}
		f.Defs[n.Name] = n
		if n.Off == 0 || p.Key == s {
			n.Atom.Names = append(n.Atom.Names, n)
		}
	}
	for i, s := range o.Symbols { // a function that stands in for one that nobody has
		if s != nil && s.Instead >= 0 && refs[i].Atom == nil && refs[s.Instead].Atom != nil {
			*refs[i] = *refs[s.Instead]
		}
	}
	for i, p := range o.Sections {
		if pieces[i] == nil {
			continue
		}
		for _, r := range p.Relocs {
			a, off := find(i, uint64(r.Off))
			size := uint64(4)
			if r.Type == coff.Addr64 {
				size = 8
			}
			if r.Type == coff.None {
				continue
			}
			if off+size > uint64(len(a.Data)) {
				return fmt.Errorf("a relocation of %s is outside of it", p.Name)
			}
			out := Reloc{Off: off, Sym: refs[r.Symbol]}
			if size == 8 {
				out.Add = int64(le.Uint64(a.Data[off:]))
			} else {
				out.Add = int64(int32(le.Uint32(a.Data[off:])))
			}
			clear(a.Data[off : off+size])
			switch {
			case r.Type == coff.Addr64:
				out.Kind = Abs64
			case r.Type == coff.Addr32:
				out.Kind = Abs32
			case r.Type == coff.Addr32NB:
				out.Kind = ImageRel32
			case r.Type >= coff.Rel32 && r.Type <= coff.Rel32Plus:
				out.Kind = PCRel32
				out.Add -= 4 + int64(r.Type-coff.Rel32)
				if a.Kind == Text && off > 0 && (a.Data[off-1] == 0xe8 || a.Data[off-1] == 0xe9) && (off < 2 || a.Data[off-2] != 0x0f) {
					out.Kind = Call32
				}
			case r.Type == coff.SecRel:
				out.Kind, out.ThreadLocal = TLSOff32, true
			default:
				out.Kind, out.Type = Unknown, uint32(r.Type)
			}
			a.Relocs = append(a.Relocs, out)
		}
		for _, c := range pieces[i] {
			slices.SortStableFunc(c.atom.Relocs, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
		}
	}
	// clang refers to some things by their sections. Here each has what it is in.
	whole := map[*Sym]int{}
	for i, s := range o.Symbols {
		if s != nil && s.Whole && s.Section > 0 {
			whole[refs[i]] = s.Section - 1
		}
	}
	exact := func(a *Atom) {
		for i := range a.Relocs {
			r := &a.Relocs[i]
			section, ok := whole[r.Sym]
			if !ok || len(pieces[section]) < 2 {
				continue
			}
			behind := int64(0) // what the addend counts from
			if r.Kind == PCRel32 || r.Kind == Call32 {
				behind = 4 + int64(r.Tail)
			}
			at := r.Add + behind
			if to, off := find(section, uint64(at)); to != nil && at >= 0 {
				if tables[a] && r.Off%unwindEntry == 4 && i > 0 && a.Relocs[i-1].Sym.Atom != nil { // the end of a function
					to = a.Relocs[i-1].Sym.Atom
					off = uint64(at) - (to.Addr - uint64(section+1)<<32)
				}
				r.Sym, r.Add = &Sym{Atom: to, Start: true}, int64(off)-behind
			}
		}
	}
	for i := range o.Sections {
		for _, c := range pieces[i] {
			if c.atom.Kind == Text {
				c.atom.tails()
			}
			if exact(c.atom); tables[c.atom] {
				f.unwinding(c.atom)
			}
		}
	}
	for _, a := range f.Atoms {
		if a.Kind == Text {
			f.trimCode(a)
		}
	}
	if err := f.nameAsProgram(o); err != nil {
		return err
	}
	f.Sections = func() ([]DebugSection, error) { return nil, fs.ErrNotExist }
	return nil
}

// handling matches the names of what belongs to a function that handles exceptions.
var handling = regexp.MustCompile(`^(__catch|__tryend|\?(catch|dtor|filt|fin))\$`)

// inBlock matches the number of a block in the name of something in a function. Any block
// before it in that function changes that number.
var inBlock = regexp.MustCompile(`@\?(\d|[A-P]+@)\?`)

// nameAsProgram gives each symbol the name that the program has for it as Raw: a PDB has
// the one of the source for what only this file can use. Name doesn't depend on
// the blocks of a function that come before.
func (f *File) nameAsProgram(o *coff.Object) error {
	list, err := codeview.Statics(o)
	if err != nil {
		return err
	}
	as := map[uint64]string{}
	for i, n := range codeview.Unique(list) {
		if n != "" {
			as[list[i].Place()] = n
		}
	}
	type numbered struct {
		*Sym
		numbers []int
	}
	same := map[string][]numbered{}
	for _, a := range f.Atoms {
		for _, n := range a.Names {
			if is := as[a.Addr+n.Off]; !n.Global && is != n.Name {
				n.Raw = is
			}
			m := numbered{Sym: n}
			name := inBlock.ReplaceAllStringFunc(n.Name, func(s string) string {
				m.numbers = append(m.numbers, blockNumber(s[2:len(s)-1]))
				return "@?*?"
			})
			if m.numbers != nil {
				same[name] = append(same[name], m)
			}
		}
	}
	for name, in := range same {
		slices.SortFunc(in, func(a, b numbered) int { return slices.Compare(a.numbers, b.numbers) })
		for i, n := range in {
			raw := cmp.Or(n.Raw, n.Name)
			as := name
			if i > 0 {
				as += fmt.Sprint("#", i+1)
			}
			f.rename(n.Sym, as)
			n.Raw = raw
		}
	}
	return nil
}

// blockNumber reads a number as Microsoft's compiler writes it in a name.
func blockNumber(s string) (n int) {
	if len(s) == 1 && s[0] <= '9' {
		return int(s[0]-'0') + 1
	}
	for _, c := range strings.TrimSuffix(s, "@") {
		n = n<<4 | int(c-'A')
	}
	return n
}

// trimCode leaves out what fills up to the next function.
func (f *File) trimCode(a *Atom) {
	n := uint64(0)
	for _, fr := range f.Frames[a] {
		if rs := fr.FDE.Relocs; len(rs) > 1 {
			n = max(n, uint64(int64(rs[1].Sym.Off)+rs[1].Add))
		}
	}
	if n == 0 { // it calls nothing
		for at := 0; at < len(a.Data); {
			in, ok := x86.Decode(a.Data[at:])
			if !ok {
				return
			}
			code := a.Data[at : at+in.Len]
			if at += in.Len; !filler(code) {
				n = uint64(at)
			}
		}
	}
	if n > 0 && n < a.Size {
		a.Data, a.Size = a.Data[:n], n
	}
}

// filler reports whether an instruction does nothing, or only stops a program that gets there.
func filler(code []byte) bool {
	code = bytes.TrimLeft(code, "\x66\x2e")
	return len(code) == 1 && (code[0] == 0x90 || code[0] == 0xcc) || len(code) > 2 && code[0] == 0x0f && code[1] == 0x1f
}

func alignment(size uint64) uint64 {
	n := uint64(1)
	for n < size && size%(2*n) == 0 {
		n *= 2
	}
	return n
}

func coffKind(p *coff.Piece) Kind {
	switch {
	case p.Flags&coff.Code != 0:
		return Text
	case strings.HasPrefix(p.Name, ".CRT$"):
		return Init
	case strings.HasPrefix(p.Name, ".tls"):
		return TLS
	case p.Flags&coff.Zero != 0:
		return BSS
	case p.Flags&coff.Write == 0:
		return ROData
	}
	return Data
}

// trimText leaves out what fills up to the next text.
func (a *Atom) trimText() {
	if len(a.Relocs) > 0 {
		return
	}
	const end = 2 // of a text with wide characters
	n := len(bytes.TrimRight(a.Data, "\x00"))
	a.Data = a.Data[:min(n+n%end+end, len(a.Data))]
	a.Size = uint64(len(a.Data))
}

// unwindEntry is the size of what .pdata has for a function.
const unwindEntry = 12

// unwinding splits the table that says how to leave functions: where one begins and
// ends, and where that is described.
func (f *File) unwinding(table *Atom) {
	rs := table.Relocs
	for at := uint64(0); at+unwindEntry <= uint64(len(table.Data)); at += unwindEntry {
		rec := &Record{Data: table.Data[at : at+unwindEntry]}
		for ; len(rs) > 0 && rs[0].Off < at+unwindEntry; rs = rs[1:] {
			r := rs[0]
			r.Off -= at
			rec.Relocs = append(rec.Relocs, r)
		}
		if len(rec.Relocs) > 0 && rec.Relocs[0].Off == 0 && rec.Relocs[0].Sym.Atom != nil {
			fn := rec.Relocs[0].Sym.Atom
			f.Frames[fn] = append(f.Frames[fn], &Frame{Func: fn, FDE: rec})
		}
	}
}

// described writes how a function is left, and what it catches. A catch block has
// only the first of its own: the rest is its function's, which refers to the block.
func (f *File) described(w *text, a *Atom) {
	for _, fr := range f.Frames[a] {
		for _, r := range fr.FDE.Relocs {
			fmt.Fprintf(w, "\nunwind %d ", r.Off)
			t := r.Sym.Atom
			switch {
			case t == a:
				fmt.Fprint(w, int64(r.Sym.Off)+r.Add)
			case t != nil && IsPart(a.Name()):
				fmt.Fprintf(w, "%d %x", int64(r.Sym.Off)+r.Add, bytes.TrimRight(t.Data, "\x00"))
				for _, r := range t.Relocs {
					if r.Sym.Atom == nil {
						fmt.Fprintf(w, " %d %s", r.Off, r.Sym.Name)
					}
				}
			default:
				f.target(w, a, r, r.Sym)
			}
		}
	}
}
