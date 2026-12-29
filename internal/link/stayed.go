package link

import (
	"slices"
	"strings"
	"unicode"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// stayed reports whether the source confirms that the lambdas of a scope are
// where they were. An optimised file doesn't have the code of each, and if one is
// removed, one edited and one added, there are as many as before.
func stayed(old, new map[string]obj.Lambda, ids []string) bool {
	var changed []string
	for _, id := range ids {
		if o, n := old[id], new[id]; o.Body == "" || o.Head != n.Head || o.Body != n.Body {
			changed = append(changed, id)
		}
	}
	if len(changed) < 2 {
		return true
	}
	heads := map[string]int{} // by word: lambdas whose place has it, before or now
	for _, id := range changed {
		words := slices.Concat(strings.Fields(old[id].Head), strings.Fields(new[id].Head))
		slices.Sort(words)
		for _, w := range slices.Compact(words) {
			if strings.ContainsFunc(w, func(r rune) bool { return r == '"' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }) {
				heads[w]++
			}
		}
	}
	var left []string // those without a place of their own
	for _, id := range changed {
		o, n := old[id], new[id]
		if o.Body == "" || n.Body == "" {
			return false
		}
		alone := o.Head == n.Head && slices.ContainsFunc(strings.Fields(o.Head), func(w string) bool { return heads[w] == 1 })
		for _, other := range changed {
			if n.Body == old[other].Body && n.Body != o.Body {
				return false
			}
		}
		if !alone {
			left = append(left, id)
		}
	}
	first := func(id string) bool {
		return old[id].Head+old[id].Body != old[left[0]].Head+old[left[0]].Body || new[id].Head+new[id].Body != new[left[0]].Head+new[left[0]].Body
	}
	if len(left) < 2 || !slices.ContainsFunc(left, first) {
		return true
	}
	var has [2][]map[string]bool
	for i, all := range []map[string]obj.Lambda{old, new} {
		for _, id := range left {
			words := map[string]bool{}
			for _, w := range strings.Fields(all[id].Head) {
				words["head "+w] = true
			}
			for _, w := range strings.Fields(all[id].Body) {
				words[w] = true
			}
			has[i] = append(has[i], words)
		}
	}
	return ownPlace(has[0], has[1])
}
