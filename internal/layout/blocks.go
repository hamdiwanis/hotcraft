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

// variable is the name that static variables of one function share.
type variable struct{ in, scope, name string }

type spot struct {
	file string
	line int
	at   uint64 // its address, or 0
}

// spot notes where a static variable of a function is declared.
func (o *operators) spot(e *dwarf.Entry, scope, name, in string, loc []byte) {
	file, _ := e.Val(dwarf.AttrDeclFile).(int64)
	line, ok := e.Val(dwarf.AttrDeclLine).(int64)
	at, known := o.objects.address(loc)
	if in == "" || !ok || int(file) >= len(o.files) || o.files[file] == nil || known && o.objects.constant[at] {
		return
	}
	v, s := variable{in, scope, name}, spot{o.files[file].Name, int(line), at}
	if !slices.ContainsFunc(o.statics[v], func(o spot) bool { return known && o.at == at }) {
		o.statics[v] = append(o.statics[v], s)
	}
}

func (o *operators) blocks(out Types) {
	for _, v := range slices.SortedFunc(maps.Keys(o.statics), func(a, b variable) int { return strings.Compare(a.in+" "+a.name, b.in+" "+b.name) }) {
		list := o.statics[v]
		if len(list) < 2 {
			continue
		}
		slices.SortStableFunc(list, func(a, b spot) int { return a.line - b.line })
		var lines []int
		for _, s := range list {
			lines = append(lines, s.line)
			if s.file != list[0].file {
				return
			}
		}
		sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:16] }
		var words []string
		for _, b := range decl.Blocks(strings.Join(o.read(list[0].file), "\n"), v.name, lines) {
			words = append(words, sum(b.Around)+":"+sum(b.Own))
		}
		if words != nil {
			out.add("blocks of "+v.scope+v.name, strings.Join(words, " "), v.in)
		}
	}
}

// mixed reports whether it isn't clear which of a function's static variables
// of one name is which. Compilers number them in the order of the source.
func mixed(old, new string) difference {
	was, _ := byFunction(old)
	is, _ := byFunction(new)
	for in := range was {
		if is[in] != nil && !sameBlocks(strings.Fields(was[in][0]), strings.Fields(is[in][0])) {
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
