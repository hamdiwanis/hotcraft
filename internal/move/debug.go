package move

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// variable is a parameter or a local variable that has its place in the frame.
type variable struct {
	name      string
	typ       layout.Type
	off       int64 // of its first byte
	line      int
	scope     []span // where it can be used
	lost      bool   // hotcraft can't tell where it is
	callers   bool   // it's in the caller's frame, and only a register tells where
	file      int    // in the line table
	elsewhere bool   // declared in another file than the function
	loc       []byte // where the debug information says so
	text      bool
}

type span struct{ from, to int }

func inside(in []span, off int) bool {
	return slices.ContainsFunc(in, func(s span) bool { return off >= s.from && off < s.to })
}

func (v *variable) holds(off int64) bool {
	return !v.lost && off >= v.off && off < v.off+max(v.typ.Size, 1)
}

// FromObject describes a function in an object file.
func FromObject(f *obj.File, a *obj.Atom) (*Func, error) {
	d, at, err := f.DebugOf(a)
	if err != nil {
		return nil, err
	}
	pads, err := f.Pads(a)
	if err != nil {
		return nil, err
	}
	fn := &Func{Name: a.Name(), Code: a.Data, refs: f.Refs(a), pads: pads, arm: f.Arm64(), mach: f.MachO}
	fn.gcc = slices.ContainsFunc(f.Makers, func(s string) bool { return strings.HasPrefix(s, "GCC: ") })
	return fn, fn.describe(d, at)
}

// Renew marks references, by offset, to something that has a new address
// although it's called the same: they aren't equal to those of older code.
func (f *Func) Renew(refs map[uint64]int) {
	for off, n := range refs {
		f.refs[off] += " renewed " + strconv.Itoa(n)
	}
}

// FromProgram describes a function in an ELF program, from its address there.
func FromProgram(path, name string, addr, size uint64) (*Func, error) {
	e, err := elf.Open(path)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	fn := &Func{Name: name, addr: addr, arm: e.Machine == elf.EM_AARCH64}
	for _, s := range e.Sections {
		if s.Type == elf.SHT_PROGBITS && s.Flags&elf.SHF_EXECINSTR != 0 && addr >= s.Addr && addr+size <= s.Addr+s.Size {
			fn.Code = make([]byte, size)
			if _, err := s.ReadAt(fn.Code, int64(addr-s.Addr)); err != nil {
				return nil, err
			}
		}
	}
	fn.data = func(off int) []byte {
		at := addr + uint64(off)
		for _, s := range e.Sections {
			if s.Type == elf.SHT_PROGBITS && s.Flags&elf.SHF_ALLOC != 0 && at >= s.Addr && at < s.Addr+s.Size {
				b := make([]byte, min(s.Addr+s.Size-at, 1<<16))
				if _, err := s.ReadAt(b, int64(at-s.Addr)); err == nil {
					return append(b, 0, 0, 0, 0x80) // ends a table at the end of the section
				}
			}
		}
		return nil
	}
	d, err := e.DWARF()
	if err != nil {
		return nil, err
	}
	return fn, fn.describe(d, addr)
}

// Loose reports whether there is a way to compile the function so that its
// variables can be moved.
func (f *Func) Loose() bool { return !f.arm || f.gnu }

// LooseOptions returns the compiler's options for that. gcc's functions save no
// registers then, and no two variables share a place. -fstack-reuse=none would do
// the latter too, but it also changes the order of the code.
func (f *Func) LooseOptions() []string {
	out := []string{"-fno-stack-protector", "-fno-stack-clash-protection"}
	if !f.gcc {
		return out
	}
	out = append(out, "--param=min-size-for-stack-sharing=2147483647")
	if !f.arm {
		return append(out, "-ffixed-rbx", "-ffixed-r12", "-ffixed-r13", "-ffixed-r14", "-ffixed-r15")
	}
	for _, r := range []int{16, 17, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28} {
		out = append(out, fmt.Sprint("-ffixed-x", r))
	}
	for r := 8; r < 16; r++ {
		out = append(out, fmt.Sprint("-ffixed-v", r))
	}
	return out
}

// Breakpoint reports whether a debugger has one in code, which is at an offset
// in the running function.
func (f *Func) Breakpoint(code []byte, off int) bool {
	is := func(b []byte) bool {
		if f.arm {
			return len(b) >= 4 && le.Uint32(b)&^(0xffff<<5) == 0xd4200000
		}
		return len(b) > 0 && b[0] == 0xcc
	}
	if f.arm {
		for at := (off + 3) &^ 3; at < min(off+len(code), len(f.Code)); at += 4 {
			if is(code[at-off:]) && !is(f.Code[at:]) {
				return true
			}
		}
		return false
	}
	return slices.ContainsFunc(f.ins, func(in ins) bool {
		return in.off >= off && in.off < off+len(code) && is(code[in.off-off:]) && !is(f.Code[in.off:])
	})
}

// Is reports whether code, as it runs, is this function. Its first bytes may
// have been replaced, and references are filled in.
func (f *Func) Is(code []byte, skip int) bool {
	if len(code) != len(f.Code) {
		return false
	}
	for i := range f.ins {
		in := &f.ins[i]
		linked := false
		for o := in.off; o < in.end(); o++ {
			_, ok := f.refs[uint64(o)]
			linked = linked || ok
		}
		if !linked && in.off >= skip && !bytes.Equal(code[in.off:in.end()], f.Code[in.off:in.end()]) {
			return false
		}
	}
	return true
}

func (f *Func) describe(d *dwarf.Data, addr uint64) error {
	r := d.Reader()
	cu, err := r.Next()
	if err == nil && cu != nil {
		if made, ok := cu.Val(dwarf.AttrProducer).(string); ok { // not if there are only line numbers
			f.gcc = strings.HasPrefix(made, "GNU C")
		}
	}
	f.gnu = f.gcc && f.arm && !f.mach
	if err := f.analyse(); err != nil {
		return err
	}
	if err != nil || cu == nil {
		return errors.New("it has no debug information")
	}
	if n, err := r.Next(); err == nil && n != nil { // not just line numbers
		if cu, err = r.SeekPC(addr); err != nil {
			return errors.New("it has no debug information")
		}
		if err := f.readVars(d, r, addr); err != nil {
			return err
		}
	}
	if f.arm {
		f.bases()
	}
	return f.readLines(d, cu, addr)
}

func (f *Func) readLines(d *dwarf.Data, cu *dwarf.Entry, addr uint64) error {
	lr, err := d.LineReader(cu)
	if err != nil || lr == nil {
		return errors.New("it has no line numbers")
	}
	end := addr + uint64(len(f.Code))
	f.lines = map[int]string{}
	for {
		var e dwarf.LineEntry
		if err := lr.Next(&e); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if e.EndSequence || e.Line == 0 || e.Address < addr || e.Address >= end || e.File == nil {
			continue
		}
		w := row{int(e.Address - addr), filepath.Base(e.File.Name), e.Line}
		f.lines[w.off] = fmt.Sprintf("%s:%d", w.file, w.line)
		if !e.IsStmt {
			continue
		}
		// clang enters a loop with a jump to the next instruction.
		for i := f.index(w.off); i >= 0 && i < len(f.ins)-1 && f.ins[i].flow == jump && f.ins[i].to == f.ins[i].end(); i++ {
			w.off = f.ins[i].to
		}
		if n := len(f.rows); n > 0 && f.rows[n-1].off == w.off {
			f.rows[n-1] = w
			continue
		} else if i := f.index(w.off); n > 0 && i >= 0 && f.ins[i].guard {
			continue // still the start of the function
		}
		f.rows = append(f.rows, w)
	}
	if len(f.rows) == 0 || f.rows[0].off != 0 || !slices.IsSortedFunc(f.rows, func(a, b row) int { return a.off - b.off }) {
		return errors.New("it has no line numbers")
	}
	// clang doesn't say so if a loop begins in the middle of a line.
	for _, in := range f.ins {
		if (in.flow != jump && in.flow != branch) || f.index(in.to) < 0 || in.to > in.off {
			continue
		}
		r := f.rowAt(in.to)
		if w := f.rows[r]; w.off != in.to {
			w.off = in.to
			f.rows = slices.Insert(f.rows, r+1, w)
		}
	}
	files := lr.Files()
	for _, v := range f.vars {
		v.elsewhere = v.file < 0 || v.file >= len(files) || files[v.file] == nil || filepath.Base(files[v.file].Name) != f.rows[0].file
	}
	return nil
}

const breg7 = 0x77 // counts from the stack pointer

var errPlace = errors.New("hotcraft can't tell where its variables are")

// inner can have functions in them: gcc has a lambda's inside of the function
// that it is in.
var inner = []dwarf.Tag{dwarf.TagSubprogram, dwarf.TagLexDwarfBlock, dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType}

// readVars reads the variables of the function at addr. r is at the start of
// its compile unit.
func (f *Func) readVars(d *dwarf.Data, r *dwarf.Reader, addr uint64) error {
	for deep := false; ; {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil || e.Tag == dwarf.TagCompileUnit {
			if deep {
				return errors.New("it has no debug information")
			}
			deep = true
			if _, err := r.SeekPC(addr); err != nil {
				return err
			}
			continue
		}
		if low, ok := e.Val(dwarf.AttrLowpc).(uint64); ok && e.Tag == dwarf.TagSubprogram && low == addr {
			base, err := f.frameBase(e)
			if err != nil || !e.Children {
				return err
			}
			return f.scope(d, r, addr, base, []span{{0, len(f.Code)}}, 0)
		}
		if e.Children && e.Tag != dwarf.TagNamespace && !(deep && slices.Contains(inner, e.Tag)) {
			r.SkipChildren()
		}
	}
}

// frameBase returns the place that the debug information counts from.
func (f *Func) frameBase(e *dwarf.Entry) (int64, error) {
	const cfa, reg0 = 0x9c, 0x50
	b, _ := e.Val(dwarf.AttrFrameBase).([]byte)
	if len(b) == 1 && b[0] == cfa {
		return 0, nil
	} else if len(b) == 1 {
		if at, ok := f.register(b[0] - reg0); ok {
			return at, nil
		}
	}
	return 0, errPlace
}

// register returns where a register points, by its number in the debug
// information.
func (f *Func) register(n byte) (at int64, ok bool) {
	fp, sp := byte(6), byte(7)
	if f.arm {
		fp, sp = x29, sp64
	}
	switch {
	case n == fp && f.hasFP:
		return f.fp, true
	case n == sp:
		return f.body, true
	}
	return 0, false
}

const gnuCallSite dwarf.Tag = 0x4109

func (f *Func) scope(d *dwarf.Data, r *dwarf.Reader, addr uint64, base int64, in []span, depth int) error {
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil || e.Tag == 0 {
			return nil
		}
		switch e.Tag {
		case dwarf.TagFormalParameter, dwarf.TagVariable:
			v, err := f.variable(d, e, base)
			if err != nil {
				return err
			}
			if v != nil {
				v.scope = in
				f.vars = append(f.vars, v)
			}
		case dwarf.TagLexDwarfBlock:
			rs, err := d.Ranges(e)
			if err != nil {
				return err
			}
			inner := []span{}
			for _, x := range rs {
				inner = append(inner, span{int(x[0] - addr), int(x[1] - addr)})
			}
			if e.Children {
				if err := f.scope(d, r, addr, base, inner, depth+1); err != nil {
					return err
				}
			}
			continue
		case dwarf.TagInlinedSubroutine:
			rs, err := d.Ranges(e)
			if err != nil {
				return err
			}
			for _, x := range rs {
				f.inlined = append(f.inlined, span{int(x[0] - addr), int(x[1] - addr)})
			}
		case dwarf.TagCallSite, gnuCallSite: // compilers describe these only then
			return errors.New("it is built with optimisation")
		case dwarf.TagSubprogram:
			if e.Val(dwarf.AttrLowpc) != nil && e.Val(dwarf.AttrSpecification) == nil && e.Val(dwarf.AttrObjectPointer) == nil {
				return errors.New("it has a function inside")
			}
		}
		if e.Children {
			r.SkipChildren()
		}
	}
}

// variable returns nil for one that isn't in the frame.
func (f *Func) variable(d *dwarf.Data, e *dwarf.Entry, base int64) (*variable, error) {
	const addrOp, addrx, tls, gnuTLS, breg0, fbreg, deref = 0x03, 0xa1, 0x9b, 0xe0, 0x70, 0x91, 0x06
	v := &variable{file: -1}
	v.name, _ = e.Val(dwarf.AttrName).(string)
	if n, ok := e.Val(dwarf.AttrDeclLine).(int64); ok {
		v.line = int(n)
	}
	if o, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset); ok && v.name == "" {
		r := d.Reader()
		r.Seek(o)
		if a, err := r.Next(); err == nil && a != nil {
			v.name, _ = a.Val(dwarf.AttrName).(string)
			if n, ok := a.Val(dwarf.AttrDeclLine).(int64); ok {
				v.line = int(n)
			}
			e = &dwarf.Entry{Offset: e.Offset, Tag: e.Tag, Field: append(slices.Clone(e.Field), a.Field...)}
		}
	}
	if n, ok := e.Val(dwarf.AttrDeclFile).(int64); ok {
		v.file = int(n)
	}
	at := e.Val(dwarf.AttrLocation)
	if at == nil {
		return nil, nil // declared elsewhere, or a constant
	}
	loc, _ := at.([]byte)
	v.loc = loc
	if n := len(loc); n > 0 && (loc[0] == addrOp || loc[0] == addrx || loc[n-1] == tls || loc[n-1] == gnuTLS) {
		return nil, nil
	}
	var err error
	if v.typ, err = layout.TypeOf(d, e); err != nil {
		return nil, err
	}
	v.text = isText(d, e)
	off, n := int64(0), 0
	if len(loc) > 1 {
		if at, ok := f.register(loc[0] - breg0); ok {
			base = at
			off, n = sleb(loc[1:])
		} else if loc[0] == fbreg {
			off, n = sleb(loc[1:])
		}
	}
	v.off = base + off
	if !f.arm && !f.bySP && n > 0 && loc[0] == breg7 {
		n = 0
	}
	pointer := func(o *variable) bool { return !o.lost && o.off == v.off && o.typ.Size == 8 }
	switch rest := loc[min(1+n, len(loc)):]; {
	case n == 0:
		v.lost = true
		v.callers = f.gnu && e.Tag == dwarf.TagFormalParameter && v.typ.Size > 16 && len(loc) == 2 && loc[0] >= breg0+19 && loc[0] <= breg0+28 && loc[1] == 0
	case len(rest) == 0:
	case rest[0] == deref && (len(rest) == 1 || slices.ContainsFunc(f.vars, pointer)): // a pointer to it, or to a closure that has it
		v.typ.Name, v.typ.Size = "&"+v.typ.Name, 8
	default:
		v.lost = true
	}
	return v, nil
}

// Correct is for a debugger. It writes the variables' places in a function that
// Arrange made into d, the debug information of the compile it was made from.
// d has the function at addr. A place that needs more bytes than there are is
// replaced with an expression that debuggers call an error.
func (f *Func) Correct(d *dwarf.Data, addr uint64) error {
	g := &Func{Name: f.Name, Code: f.Code, refs: f.refs, pads: f.pads, arm: f.arm, mach: f.mach}
	if err := g.describe(d, addr); err != nil {
		return err
	}
	if !slices.EqualFunc(f.vars, g.vars, func(a, b *variable) bool { return a.name == b.name && a.line == b.line }) {
		return errCompiled
	}
	if len(g.inlined) > 0 || slices.ContainsFunc(g.vars, func(v *variable) bool { return len(v.loc) == 0 }) {
		return errPlace // that of other variables
	}
	for i, v := range g.vars {
		by := f.vars[i].off - v.off
		if v.loc[0] == breg7 {
			by -= f.body - g.body
		}
		if by == 0 && !v.lost {
			continue
		}
		off, n := sleb(v.loc[1:])
		if limit := int64(1) << max(7*n-1, 0); v.lost || off+by < -limit || off+by >= limit {
			copy(v.loc, bytes.Repeat([]byte{0x96}, len(v.loc))) // DW_OP_nop
			continue
		}
		for k := range n {
			v.loc[1+k] = byte((off+by)>>(7*k))&0x7f | 0x80
		}
		v.loc[n] &^= 0x80
	}
	return nil
}

func sleb(b []byte) (v int64, n int) {
	shift := uint(0)
	for i, c := range b {
		v |= int64(c&0x7f) << shift
		if shift += 7; c&0x80 == 0 {
			if c&0x40 != 0 && shift < 64 {
				v |= -1 << shift
			}
			return v, i + 1
		}
	}
	return 0, 0
}
