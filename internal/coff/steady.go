package coff

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// inBlock matches the number of a block in the name of something in a function. Any block
// before it in that function changes that number.
var inBlock = regexp.MustCompile(`@\?(\d|[A-P]+@)\?`)

// Steady returns names that don't depend on the blocks of a function that come before, for
// those of a file that do.
func Steady(names []string) map[string]string {
	type numbered struct {
		name    string
		numbers []int
	}
	same := map[string][]numbered{}
	for _, n := range names {
		if !strings.Contains(n, "@?") {
			continue
		}
		m := numbered{name: n}
		name := inBlock.ReplaceAllStringFunc(n, func(s string) string {
			m.numbers = append(m.numbers, blockNumber(s[2:len(s)-1]))
			return "@?*?"
		})
		if m.numbers != nil && !slices.ContainsFunc(same[name], func(o numbered) bool { return o.name == n }) {
			same[name] = append(same[name], m)
		}
	}
	out := map[string]string{}
	for name, in := range same {
		slices.SortFunc(in, func(a, b numbered) int { return slices.Compare(a.numbers, b.numbers) })
		for i, n := range in {
			if out[n.name] = name; i > 0 {
				out[n.name] += fmt.Sprint("#", i+1)
			}
		}
	}
	return out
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
