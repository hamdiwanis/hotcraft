package layout

import (
	"crypto/sha256"
	"debug/dwarf"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/decl"
)

// variable is the name that static variables of one function share, or its
// classes. Those have class in front of the scope.
type variable struct{ in, scope, name string }

const class = "class "

type spot struct {
	file string
	line int
	at   uint64 // its address, or 0
}

// spot notes where a static variable of a function is declared.
func (o *operators) spot(e *dwarf.Entry, scope, name, in string, loc []byte) {
	at, known := o.objects.address(loc)
	if in == "" || known && o.objects.constant[at] {
		return
	}
	v := variable{in, scope, name}
	if !slices.ContainsFunc(o.statics[v], func(o spot) bool { return known && o.at == at }) {
		o.statics[v] = append(o.statics[v], o.place(e, at))
	}
}

func (o *operators) place(e *dwarf.Entry, at uint64) spot {
	line, _ := e.Val(dwarf.AttrDeclLine).(int64)
	s := spot{"", int(line), at}
	if file, _ := e.Val(dwarf.AttrDeclFile).(int64); int(file) < len(o.files) && o.files[file] != nil {
		s.file = o.files[file].Name
	}
	return s
}

// local notes where a class of a function is, if it has methods. Compilers number
// those of one name, and what is static in them.
func (o *operators) local(d *data, e *dwarf.Entry, scope, name string) error {
	if o.in == "" || o.in == nowhere || o.member || !e.Children {
		return nil
	}
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for {
		c, err := r.Next()
		if err != nil || c == nil || c.Tag == 0 {
			return err
		}
		own := c.Tag == dwarf.TagSubprogram && c.Val(dwarf.AttrArtificial) == nil // the compiler writes others
		if own || c.Tag == dwarf.TagInheritance {
			v := variable{o.in, class + scope, name}
			o.statics[v] = append(o.statics[v], o.place(e, 0))
			return nil
		}
		if c.Children {
			r.SkipChildren()
		}
	}
}

// unknown stands for the blocks of variables that aren't all in one file that can
// be read. What the function does follows, from Sure.
const unknown = "?"

func (o *operators) blocks(out Types) {
	if o.source == nil {
		return
	}
	for _, v := range slices.SortedFunc(maps.Keys(o.statics), func(a, b variable) int { return strings.Compare(a.in+" "+a.name, b.in+" "+b.name) }) {
		list := o.statics[v]
		kind, classes := decl.Static, strings.HasPrefix(v.scope, class)
		if len(list) < 2 {
			if classes {
				out.add("blocks of "+v.scope+v.name, "one", v.in)
			}
			continue
		}
		if classes {
			kind = decl.Class
		}
		if slices.ContainsFunc(list, func(s spot) bool { return s.line == 0 }) {
			list = o.inside(v, kind, len(list)) // CodeView doesn't say where they are
		}
		slices.SortStableFunc(list, func(a, b spot) int { return a.line - b.line })
		var lines []int
		for _, s := range list {
			lines = append(lines, s.line)
		}
		sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:16] }
		var words []string
		if len(list) > 0 && !slices.ContainsFunc(list, func(s spot) bool { return s.file != list[0].file }) {
			for _, b := range o.file(list[0].file).Blocks(kind, v.name, lines) {
				words = append(words, sum(b.Around)+":"+sum(b.Own))
			}
		}
		if words == nil {
			words = []string{unknown}
		}
		out.add("blocks of "+v.scope+v.name, strings.Join(words, " "), v.in)
	}
}

// inside finds variables in the text of their function, or returns nil.
func (o *operators) inside(v variable, kind []string, n int) (out []spot) {
	fn := o.begins[v.in]
	if fn.line == 0 {
		return nil
	}
	for _, l := range o.file(fn.file).Inside(kind, v.name, fn.line) {
		out = append(out, spot{file: fn.file, line: l})
	}
	if len(out) != n {
		return nil
	}
	return out
}

// Sure adds what functions do where their blocks are unknown: while that stays
// the same, no variable became another one. does gets the function's symbol.
func (t Types) Sure(does func(symbol string) string) {
	for n, all := range t {
		if !strings.HasPrefix(n, "blocks of ") {
			continue
		}
		classes := strings.HasPrefix(n, "blocks of "+class)
		lines := strings.Split(all, "\n")
		for i, l := range lines {
			if in, ok := strings.CutPrefix(l, unknown+"\t"); ok {
				of := in
				if classes { // their methods are functions of their own
					of = ""
				}
				lines[i] = unknown + " " + does(of) + "\t" + in
			}
		}
		t[n] = strings.Join(lines, "\n")
	}
}

// mixed reports whether it isn't clear which of a function's static variables or
// classes of one name is which. Compilers number them in the order of the source.
func mixed(old, new string, classes bool) difference {
	was, _ := byFunction(old)
	is, _ := byFunction(new)
	for in := range was {
		if is[in] == nil || was[in][0] == is[in][0] {
			continue
		}
		old, new := strings.Fields(was[in][0]), strings.Fields(is[in][0])
		if old[0] == unknown || new[0] == unknown || !sameBlocks(old, new) || classes && len(old) != len(new) {
			return unclear
		}
	}
	return alike
}

func sameBlocks(was, is []string) bool {
	if len(was) != len(is) {
		return true // the number of the variables says it
	}
	var changed []int
	places := map[string]bool{}
	stay := true
	for i := range was {
		before, _, _ := strings.Cut(was[i], ":")
		now, _, _ := strings.Cut(is[i], ":")
		stay = stay && before == now && !places[now]
		places[now] = true
		if was[i] != is[i] {
			changed = append(changed, i)
		}
	}
	for _, i := range changed {
		for _, j := range changed {
			_, own, _ := strings.Cut(was[j], ":")
			if i != j && (is[i] == was[j] || strings.HasSuffix(is[i], ":"+own) && !strings.HasSuffix(was[i], ":"+own)) {
				return false // that one's block
			}
		}
	}
	return len(changed) < 2 || stay
}
