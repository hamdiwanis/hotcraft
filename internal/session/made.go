package session

import (
	"bytes"
	"regexp"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const counter = "__COUNTER__"

var (
	definition = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*define[ \t]+(\w+)((?:.*\\\r?\n)*.*)`)
	named      = regexp.MustCompile(`[A-Za-z_]\w*`)
)

// counted leaves out the names with a number that isn't from the line and that no
// macro counts: DEF(1) can make count1.
func (u *unit) counted(made []obj.Made, files []string) []obj.Made {
	if !slices.ContainsFunc(made, func(m obj.Made) bool { return m.Counts }) {
		return made
	}
	slices.Sort(files)
	var texts [][]byte
	counts := false
	for _, f := range slices.Compact(files) {
		b, _ := u.text(f)
		texts, counts = append(texts, b), counts || bytes.Contains(b, []byte(counter))
	}
	uses := map[string][]string{}
	for _, b := range texts {
		if !counts {
			break
		}
		for _, d := range definition.FindAllSubmatch(b, -1) {
			for _, w := range named.FindAll(d[2], -1) {
				uses[string(d[1])] = append(uses[string(d[1])], string(w))
			}
		}
	}
	return slices.DeleteFunc(made, func(m obj.Made) bool {
		if !m.Counts || !counts {
			return m.Counts
		}
		todo, seen := named.FindAllString(m.Text, -1), map[string]bool{}
		for i := 0; i < len(todo); i++ {
			if n := todo[i]; !seen[n] {
				seen[n], todo = true, append(todo, uses[n]...)
			}
		}
		return !seen[counter]
	})
}

// renamed returns the types with the names that a file has in the program.
func renamed(t layout.Types, f *obj.File) layout.Types {
	return t.Reword(f.Reword).Rename(f.Renumbered)
}
