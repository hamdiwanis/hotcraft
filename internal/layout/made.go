package layout

import (
	"debug/dwarf"
	"slices"
)

// owner is a class or a function in the debug information, with the types that
// it is a template for.
type owner struct {
	in    *owner
	class dwarf.Offset // the lambda's class, if it is one
	types []dwarf.Offset
	bases []dwarf.Offset // gcc doesn't say what a tuple is for, but its bases do
}

// made finds the lambda of each function that only exists because of one, such as
// the call in a std::function: gcc leaves out the symbol of a body that it copied
// into that.
func (o *operators) made(d *data) error {
	classes := map[dwarf.Offset]dwarf.Offset{} // with the declaration of the call
	for decl, e := range o.class {
		if len(o.body[decl]) == 0 {
			classes[e.Offset] = decl
		}
	}
	if len(classes) == 0 {
		return nil
	}
	type concrete struct {
		entry  dwarf.Offset
		symbol string
	}
	owners, bodies := map[dwarf.Offset]*owner{}, []concrete{}
	var open []*owner
	r := d.Reader()
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil {
			break
		}
		if e.Tag == 0 {
			open = open[:max(0, len(open)-1)]
			continue
		}
		var in *owner
		if len(open) > 0 {
			in = open[len(open)-1]
		}
		this := in
		switch e.Tag {
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType, dwarf.TagSubprogram:
			this = &owner{in: in}
			owners[e.Offset] = this
			if _, ok := classes[e.Offset]; ok {
				this.class = e.Offset
			}
			if e.Tag == dwarf.TagSubprogram && e.Val(dwarf.AttrLowpc) != nil {
				if s := o.symbol(e); s != "" {
					bodies = append(bodies, concrete{e.Offset, s})
				}
			}
		case dwarf.TagTemplateTypeParameter:
			if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok && in != nil {
				in.types = append(in.types, at)
			}
		case dwarf.TagInheritance:
			if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok && in != nil {
				in.bases = append(in.bases, at)
			}
		}
		if e.Children {
			open = append(open, this)
		}
	}

	// of returns the lambdas that a class or function is made for.
	var of func(w *owner, depth int) []dwarf.Offset
	of = func(w *owner, depth int) (out []dwarf.Offset) {
		if w.class != 0 {
			return []dwarf.Offset{w.class}
		}
		for _, l := range [][]dwarf.Offset{w.types, w.bases} {
			for _, at := range l {
				if t := owners[behind(d.Data, at)]; t != nil && depth < 8 {
					out = append(out, of(t, depth+1)...)
				}
			}
			if len(out) > 0 {
				break
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	for _, b := range bodies {
		for _, at := range origins(d.Data, b.entry) {
			var found []dwarf.Offset
			for w := owners[at]; w != nil && len(found) == 0; w = w.in {
				found = of(w, 0)
			}
			if len(found) > 0 {
				if len(found) == 1 {
					decl := classes[found[0]]
					o.body[decl] = append(o.body[decl], b.symbol)
				}
				break
			}
		}
	}
	return nil
}

// behind returns the type that a reference, a pointer or a const one is about.
func behind(d *dwarf.Data, at dwarf.Offset) dwarf.Offset {
	r := d.Reader()
	for range 5 {
		r.Seek(at)
		e, err := r.Next()
		if err != nil || e == nil {
			break
		}
		switch e.Tag {
		case dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType, dwarf.TagTypedef:
		default:
			return at
		}
		next, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			break
		}
		at = next
	}
	return at
}

// origins returns the entry of a function and those that it refers to.
func origins(d *dwarf.Data, at dwarf.Offset) []dwarf.Offset {
	out := []dwarf.Offset{at}
	r := d.Reader()
	for range 4 {
		r.Seek(at)
		e, err := r.Next()
		if err != nil || e == nil {
			break
		}
		next, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset)
		if !ok {
			next, ok = e.Val(dwarf.AttrSpecification).(dwarf.Offset)
		}
		if !ok {
			break
		}
		at = next
		out = append(out, at)
	}
	return out
}
