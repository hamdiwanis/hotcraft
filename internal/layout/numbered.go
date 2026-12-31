package layout

import (
	"cmp"
	"debug/dwarf"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type numbered struct {
	obj.Made
	spot
}

var digits = regexp.MustCompile(`\d+`)

// note notes a variable or a function if its name isn't in the source and has a
// number in it.
func (o *operators) note(e *dwarf.Entry, name, in string, function bool) {
	if o.source == nil || !digits.MatchString(name) {
		return
	}
	if external, _ := e.Val(dwarf.AttrExternal).(bool); external && in == "" || e.Val(dwarf.AttrDeclaration) != nil {
		return
	}
	at := o.place(e, 0)
	if at.line == 0 || at.file == "" {
		return
	}
	src := o.file(at.file)
	if src.Has(name) || slices.ContainsFunc(o.numbered, func(m numbered) bool { return m.In == in && m.Name == name }) {
		return
	}
	text, around, last := src.Statement(at.line)
	if last == 0 {
		return
	}
	m := numbered{obj.Made{In: in, Name: name, Text: text, Around: around, Func: function, Counts: true}, at}
	for _, d := range digits.FindAllStringIndex(name, -1) {
		n, err := strconv.Atoi(name[d[0]:d[1]])
		if line := err == nil && n >= at.line && n <= last; line || m.Counts {
			m.Base, m.Counts = name[:d[0]]+"#"+name[d[1]:], !line
		}
	}
	o.numbered = append(o.numbered, m)
}

func (o *operators) inOrder() (out []obj.Made) {
	slices.SortStableFunc(o.numbered, func(a, b numbered) int { return cmp.Or(strings.Compare(a.file, b.file), a.line-b.line) })
	for _, m := range o.numbered {
		out = append(out, m.Made)
	}
	return out
}

// Reword returns the types with other names for variables and functions.
func (t Types) Reword(to func(string) string) Types {
	out := make(Types, len(t))
	for n, all := range t {
		lines := strings.Split(all, "\n")
		for i, l := range lines {
			if l, in, ok := strings.Cut(l, "\t"); ok {
				lines[i] = l + "\t" + to(in)
			}
		}
		out[to(n)] = strings.Join(lines, "\n")
	}
	return out
}
