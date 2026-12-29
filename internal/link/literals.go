package link

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// checkLiterals refuses a save if a compound literal could lose its memory. A
// literal is called after what leads to it, as in *devs[1].total, so checkRows
// makes sure that the elements of an array are the same ones as before.
func (l *linker) checkLiterals(source string, old, new *obj.File) {
	l.checkHidden(old, new)
	for _, n := range slices.Sorted(maps.Keys(new.Temps)) {
		s, was, is := new.Defs[n], old.Temps[n], new.Temps[n]
		if was != "" && was != is && s != nil && s.Atom != nil && s.Atom.Kind != obj.ROData {
			l.reason("a temporary object that %s refers to is another one now, and its value would be lost", leader("*"+is))
		}
	}
	gone, fresh := map[string]bool{}, map[string]bool{}
	apart := func(from, in *obj.File, out map[string]bool) {
		for n, s := range from.Defs {
			if v := leader(n); v != "" && in.Defs[n] == nil && s.Atom.Kind != obj.ROData && !cut(n, from, in) {
				out[v] = true
			}
		}
	}
	apart(old, new, gone)
	apart(new, old, fresh)
	for _, v := range slices.Sorted(maps.Keys(gone)) {
		if _, stays := new.Vars[v]; fresh[v] || stays && l.Optimised[source] {
			l.reason("an unnamed array or struct in %s may have another place now, and its value would be lost", v)
		}
	}
	l.patch.commit = append(l.patch.commit, func() { new.Remember(old) })
}

// checkRows refuses a save if elements of an array changed places and lead to
// compound literals. The array may come from another file.
func (l *linker) checkRows() {
	for _, c := range l.changes {
		if c.New == nil {
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(c.New.Rows)) {
			is := c.New.Rows[path]
			if was := l.rowsBefore(c.Source, path); was != nil && is.Fixed && !sameRows(was.Rows, is.Rows) {
				l.reason("elements of %s changed places or were replaced, and what they have in unnamed arrays or structs would go to another one", path)
			}
		}
	}
}

func (l *linker) rowsBefore(source, path string) *obj.Rows {
	if old := l.Objects[source]; old != nil && old.Rows[path] != nil {
		return old.Rows[path]
	}
	for _, c := range l.changes {
		if old := l.Objects[c.Source]; old != nil && old.Rows[path] != nil && (c.New == nil || c.New.Rows[path] == nil) {
			return old.Rows[path]
		}
	}
	return nil
}

// leader returns the one that leads to a compound literal.
func leader(literal string) string {
	if !strings.HasPrefix(literal, "*") {
		return ""
	}
	v := strings.TrimLeft(literal, "*(")
	if i := strings.IndexAny(v, "[.+)"); i >= 0 {
		v = v[:i]
	}
	return v
}

// cut reports whether a literal was in an element after what is the last one now.
func cut(literal string, old, new *obj.File) bool {
	for path, was := range old.Rows {
		if is := new.Rows[path]; is != nil {
			for i := len(is.Rows); i < len(was.Rows); i++ {
				if strings.Contains(literal, fmt.Sprintf("*%s[%d]", path, i)) {
					return true
				}
			}
		}
	}
	return false
}

// checkHidden is for literals that the debug information has no variable for:
// an optimising compiler can leave it out, and C23 has static ones in
// functions. They only have a number, so all that uses them must be the same.
func (l *linker) checkHidden(old, new *obj.File) {
	_, had := old.Loose(nil)
	loose, has := new.Loose(had)
	also, _ := old.Loose(has)
	maps.Copy(loose, also)
	hidden := func(a *obj.Atom) bool { return hidden(a) || loose[a] }
	users := func(f *obj.File) map[string]string {
		out := map[string]string{}
		for _, a := range f.Atoms {
			if a.Name() != "" && !obj.IsStartup(a.Name()) && slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return hidden(r.Sym.Atom) }) {
				out[a.Name()] = f.Fingerprint(a)
			}
		}
		return out
	}
	if !slices.ContainsFunc(append(slices.Clone(old.Atoms), new.Atoms...), hidden) {
		return
	}
	if !maps.Equal(users(old), users(new)) {
		l.reason("%s", nameless)
	}
}

const nameless = "nothing says which variable leads to an unnamed array or struct, and code that uses one changed"

func hidden(a *obj.Atom) bool {
	return a != nil && a.Kind != obj.ROData && a.Kind != obj.Text && obj.IsLiteral(a.Name()) && a.Name()[0] != '*'
}

// sameRows reports whether each element is surely the one that was at its place.
func sameRows(was, is [][]obj.Cell) bool {
	at := func(rows [][]obj.Cell, i int) []obj.Cell {
		if i < len(rows) {
			return rows[i]
		}
		return nil
	}
	var changed []int
	for i := range max(len(was), len(is)) {
		if !slices.Equal(at(was, i), at(is, i)) {
			changed = append(changed, i)
		}
	}
	for _, i := range changed {
		o, n := at(was, i), at(is, i)
		if o == nil || n == nil || !leads(o) && !leads(n) {
			continue
		}
		same, kin := alike(o, n)
		if leads(o) && leads(n) && !kin && !(len(changed) == 1 && len(was) == len(is) && renamed(was, o, n)) {
			return false
		}
		for _, j := range changed {
			there, _ := alike(o, at(is, j))
			back, _ := alike(at(was, j), n)
			if there = max(there, back); j != i && there > 0 && there >= same {
				return false
			}
		}
	}
	return true
}

// renamed reports whether only one member of an element differs, and one that
// stays has a number that no other element had there.
func renamed(rows [][]obj.Cell, o, n []obj.Cell) bool {
	differ, alone := 0, false
	for i, c := range o {
		if i >= len(n) || c != n[i] {
			differ++
			continue
		}
		others := 0
		for _, r := range rows {
			if i < len(r) && r[i].Content == c.Content {
				others++
			}
		}
		alone = alone || others == 1 && !c.Text && !c.Memory && strings.Trim(c.Content, "\x00") != ""
	}
	return len(o) == len(n) && differ == 1 && alone
}

func leads(row []obj.Cell) bool {
	return slices.ContainsFunc(row, func(c obj.Cell) bool { return c.Memory })
}

// alike says how much two elements have in common, and whether they may be the
// same one: a text names it, and without one, at most one member may differ.
func alike(a, b []obj.Cell) (score int, kin bool) {
	if len(a) != len(b) {
		return 0, false
	}
	texts, sameTexts, others, sameOthers := 0, 0, 0, 0
	for i, c := range a {
		same := c == b[i]
		if same {
			score++
		}
		switch {
		case c.Memory || b[i].Memory:
		case c.Text:
			if texts++; same {
				sameTexts++
				score += len(a)
			}
		default:
			if others++; same {
				sameOthers++
			}
		}
	}
	if texts > 0 {
		return score, sameTexts > 0
	}
	return score, others == 0 || sameOthers > 0 && sameOthers >= others-1
}
