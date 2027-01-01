package obj

import (
	"debug/dwarf"
	"os"
)

// Base is what the place of a local variable counts from.
type Base byte

const (
	FromCFA   Base = iota // the stack pointer before the call
	FromFrame             // the frame pointer
	FromStack             // the stack pointer after the function's start
)

// Local is where a local variable is.
type Local struct {
	Base Base
	Off  int64
}

// Pointers returns where a function has variables that are nothing but a pointer. Without
// debug information, or if the file isn't there any more, it returns nil.
func (f *File) Pointers(a *Atom) []Local {
	if f.pointers == nil {
		f.pointers = map[uint64][]Local{}
		f.readPointers()
	}
	return f.pointers[a.Addr]
}

func (f *File) readPointers() {
	if f.same == nil || !f.same() {
		return
	}
	b, err := os.ReadFile(f.Path)
	if err != nil || !f.same() {
		return
	}
	d, err := (&File{raw: b}).Debug()
	if err != nil {
		return
	}
	code := map[uint64]bool{}
	for _, a := range f.Atoms {
		if a.Kind == Text {
			code[a.Addr] = true
		}
	}
	type function struct {
		addr uint64
		base Base
		ok   bool
	}
	types := map[dwarf.Offset]bool{}
	var in []function // for each open entry
	r := d.Reader()
	for {
		e, err := r.Next()
		if e == nil || err != nil {
			return
		}
		if e.Tag == 0 {
			in = in[:max(0, len(in)-1)]
			continue
		}
		var fn function
		if n := len(in); n > 0 {
			fn = in[n-1]
		}
		switch e.Tag {
		case dwarf.TagSubprogram, dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType, dwarf.TagInlinedSubroutine:
			pc, ok := e.Val(dwarf.AttrLowpc).(uint64)
			fn = function{addr: pc}
			base, _ := e.Val(dwarf.AttrFrameBase).([]byte)
			if e.Tag == dwarf.TagSubprogram && ok && code[pc] && len(base) == 1 {
				fn.base, fn.ok = baseOf(base[0], f.arm64)
			}
		case dwarf.TagVariable, dwarf.TagFormalParameter:
			loc, _ := e.Val(dwarf.AttrLocation).([]byte)
			t, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
			if !fn.ok || !ok || len(loc) < 2 {
				break
			}
			const fbreg, breg, reg = 0x91, 0x70, 0x50
			base := fn.base
			if loc[0] != fbreg {
				if loc[0] < breg || loc[0] >= breg+32 {
					break
				} else if base, ok = baseOf(loc[0]-breg+reg, f.arm64); !ok {
					break
				}
			}
			is, known := types[t]
			if !known {
				is = isPointer(d, t)
				types[t] = is
			}
			if off, n := signed(loc[1:]); is && n == len(loc)-1 {
				f.pointers[fn.addr] = append(f.pointers[fn.addr], Local{base, off})
			}
		}
		if e.Children {
			in = append(in, fn)
		}
	}
}

func baseOf(op byte, arm64 bool) (Base, bool) {
	const cfa, reg = 0x9c, 0x50
	switch {
	case op == cfa:
		return FromCFA, true
	case !arm64 && op == reg+6, arm64 && op == reg+29:
		return FromFrame, true
	case !arm64 && op == reg+7, arm64 && op == reg+31:
		return FromStack, true
	}
	return 0, false
}

func isPointer(d *dwarf.Data, at dwarf.Offset) bool {
	r := d.Reader()
	for range 20 {
		r.Seek(at)
		e, err := r.Next()
		if err != nil || e == nil {
			return false
		}
		switch e.Tag {
		case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType:
			return true
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagRestrictType:
			var ok bool
			if at, ok = e.Val(dwarf.AttrType).(dwarf.Offset); ok {
				continue
			}
		}
		return false
	}
	return false
}

// signed reads a number of variable length, and returns how long it is.
func signed(b []byte) (v int64, n int) {
	for n < len(b) && n < 10 {
		c := b[n]
		v |= int64(c&0x7f) << (7 * n)
		if n++; c < 0x80 {
			if c&0x40 != 0 && 7*n < 64 {
				v |= -1 << (7 * n)
			}
			return v, n
		}
	}
	return 0, 0
}
