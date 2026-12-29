package link

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Macros make names with __LINE__ and __COUNTER__, and an edit above changes them.
// So what a changed file has of these gets the names of its counterparts in the
// program, which the source tells.

const unclearMade = "%s come from __LINE__ or __COUNTER__, and it isn't clear which is which now"

// Call gives what the macros of a new object made the names that it has in the
// program. next has the new objects of the save by source, or nil for a file that is gone.
func (p *Program) Call(source string, f *obj.File, next map[string]*obj.File) (*obj.File, error) {
	f = f.Compiled()
	old := p.Objects[source]
	if old == nil {
		old = &obj.File{}
	}
	if old.Compiled() == f {
		return old.Unnumbered(), nil
	}
	if len(f.Made) == 0 && len(old.Made) == 0 {
		return f, nil
	}
	c := &caller{Program: p, source: source, old: old, new: f, next: next, to: map[obj.Label]string{}, used: map[obj.Label]bool{}}
	c.now = slices.Clone(f.Made)
	for _, m := range old.Made {
		c.used[label(m)] = true
	}
	for _, outside := range []bool{true, false} { // the functions first
		var keys []obj.Made
		groups := map[obj.Made][]int{}
		for i, m := range f.Made {
			if (m.In == "") == outside {
				k := obj.Made{In: m.In, Base: m.Base, Func: m.Func}
				if groups[k] == nil {
					keys = append(keys, k)
				}
				groups[k] = append(groups[k], i)
			}
		}
		for _, k := range keys {
			if err := c.group(k, groups[k]); err != nil {
				return f, err
			}
		}
	}
	has := map[obj.Label]bool{}
	for _, m := range c.now {
		has[label(m)] = true
	}
	for _, m := range old.Made {
		if !has[label(m)] {
			m.Gone = true
			c.now = append(c.now, m)
		}
	}
	return f.Call(c.to, c.now), nil
}

func label(m obj.Made) obj.Label { return obj.Label{In: m.In, Name: m.Name} }

type caller struct {
	*Program
	source   string
	old, new *obj.File
	next     map[string]*obj.File
	to       map[obj.Label]string
	used     map[obj.Label]bool
	now      []obj.Made
}

// home is where the program has a function of the new object.
type home struct {
	in     string
	file   *obj.File
	copied bool // another file has it too, and keeps it
}

func present(f *obj.File, in string) bool {
	return f != nil && (f.Defs[in] != nil || f.Defs["_"+in] != nil || slices.ContainsFunc(f.Made, func(m obj.Made) bool { return m.In == in && !m.Gone }))
}

// homes returns the functions that the new one may be: more than one if that isn't
// clear, or none if it's new.
func (c *caller) homes(in string) []home {
	if in == "" {
		return []home{{"", c.old, false}}
	}
	in = c.new.Reworded(in, c.to)
	if present(c.old, in) {
		return []home{{in, c.old, false}}
	}
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(c.Objects)), func(src string) bool { return src == c.source })
	for _, src := range others {
		f := c.Objects[src]
		if d := cmp.Or(f.Defs[in], f.Defs["_"+in]); (d == nil || d.Weak) && present(f, in) {
			return []home{{in, f, true}}
		}
	}
	went := func(f, now *obj.File, same func(a, b string) bool) (out []home) {
		for _, m := range f.Made {
			h := home{m.In, f, false}
			if m.Gone || m.In == "" || present(now, m.In) || !same(path(m.In), path(in)) || slices.Contains(out, h) {
				continue
			}
			if !slices.ContainsFunc(f.Made, func(m obj.Made) bool { return m.Func && path(m.Name) == path(h.in) }) {
				out = append(out, h)
			}
		}
		return out
	}
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, wraps} {
		if out := went(c.old, c.new, same); len(out) > 0 {
			return out
		}
		var out []home
		for _, src := range others {
			if now, ok := c.next[src]; ok {
				out = append(out, went(c.Objects[src], now, same)...)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func (c *caller) group(k obj.Made, list []int) error {
	unclear := func(in string) error {
		what := "the names of variables like " + strings.Replace(k.Base, "#", "…", 1)
		if in != "" {
			what += " in " + in
		}
		return fmt.Errorf(unclearMade, what)
	}
	var new []obj.Made
	for _, i := range list {
		new = append(new, c.new.Made[i])
	}
	ours := func(h home) (live, gone []obj.Made) {
		for _, m := range h.file.Made {
			if m.In == h.in && m.Base == k.Base && m.Func == k.Func {
				if m.Gone {
					gone = append(gone, m)
				} else {
					live = append(live, m)
				}
			}
		}
		return live, gone
	}
	at := home{k.In, c.old, false}
	homes := slices.DeleteFunc(c.homes(k.In), func(h home) bool { live, gone := ours(h); return len(live)+len(gone) == 0 })
	if len(homes) > 1 && slices.ContainsFunc(new, c.new.Keeps) && slices.ContainsFunc(homes, func(h home) bool {
		live, _ := ours(h)
		return slices.ContainsFunc(live, h.file.Keeps)
	}) {
		return unclear(k.In)
	} else if len(homes) == 1 {
		at = homes[0]
	}
	in, now := at.in, k.In
	if k.In != "" {
		now = c.new.Reworded(k.In, c.to)
	}
	old, gone := ours(at)
	pairs, clear := counterparts(old, gone, new)
	if !clear && !at.copied {
		for i, m := range old {
			if !slices.Contains(pairs, i) && at.file.Keeps(m) {
				return unclear(in)
			}
		}
		for i, m := range new {
			if pairs[i] < 0 && c.new.Keeps(m) {
				return unclear(in)
			}
		}
	}
	old = append(old, gone...)
	taken := func(n string) bool {
		return c.used[obj.Label{In: now, Name: n}] || c.used[obj.Label{In: in, Name: n}]
	}
	name := func(i int, n string) {
		c.to[label(new[i])], c.used[obj.Label{In: now, Name: n}] = n, true
		c.now[list[i]].In, c.now[list[i]].Name = now, n
	}
	for i, o := range pairs {
		if o >= 0 {
			c.now[list[i]] = old[o].Edited(c.now[list[i]])
			name(i, old[o].Name)
		}
	}
	for i, o := range pairs {
		if o >= 0 {
			continue
		}
		n := new[i].Name
		for try := 2; taken(n); try++ {
			n = fmt.Sprint(new[i].Name, "_", try)
		}
		name(i, n)
	}
	return nil
}

// counterparts finds for each new one the place of its counterpart in old and gone,
// or -1. First come those with the same text, also if they are gone or had it before.
// Of the others, two are the same if they are in the same place between these, and if
// nothing else has more in common with them. It isn't clear if some are left that may
// be the same.
func counterparts(old, gone, new []obj.Made) (pairs []int, clear bool) {
	all := slices.Concat(old, gone)
	pairs = slices.Repeat([]int{-1}, len(new))
	paired := make([]bool, len(all))
	clear = true
	type same func(o, n obj.Made) bool
	text := func(o, n obj.Made) bool { return o.Text == n.Text }
	exact := func(o, n obj.Made) bool { return o.Text == n.Text && o.Around == n.Around }
	pair := func(from, to int, is same, several bool) {
		for _, m := range new {
			var o, n []int
			for i := from; i < to; i++ {
				if !paired[i] && is(all[i], m) {
					o = append(o, i)
				}
			}
			for i := range new {
				if pairs[i] < 0 && (exact(new[i], m) || !several && text(new[i], m)) {
					n = append(n, i)
				}
			}
			if len(o) != len(n) {
				clear = clear && (!several || from > 0 || len(o) == 0)
			} else if several || len(o) == 1 {
				for i := range n {
					pairs[n[i]], paired[o[i]] = o[i], true
				}
			}
		}
	}
	pair(0, len(old), exact, true)
	pair(0, len(old), text, false)
	pair(len(old), len(all), exact, true)
	without, before := slices.Clone(pairs), slices.Clone(paired)
	pair(0, len(old), obj.Made.Had, false)
	pair(len(old), len(all), obj.Made.Had, false)
	if slices.Contains(pairs, -1) { // so it isn't just an undo
		pairs, paired = without, before
	}
	return pairs, clear && inPlaces(old, new, pairs, paired)
}

// inPlaces pairs those with another text, and reports whether that is clear.
func inPlaces(old, new []obj.Made, pairs []int, paired []bool) bool {
	var anchors [][2]int
	crossed, last := false, -1
	for n, o := range pairs {
		if o >= 0 && o < len(old) {
			anchors = append(anchors, [2]int{o, n})
			crossed, last = crossed || o < last, o
		}
	}
	place := func(i, side int) string {
		var out strings.Builder
		for _, a := range anchors {
			fmt.Fprint(&out, a[side] < i, " ")
		}
		return out.String()
	}
	groups := map[string]*[2][]int{}
	var was, is []int
	add := func(i, side int) {
		at := place(i, side)
		if groups[at] == nil {
			groups[at] = &[2][]int{}
		}
		groups[at][side] = append(groups[at][side], i)
	}
	for i := range old {
		if !paired[i] {
			was = append(was, i)
			add(i, 0)
		}
	}
	for i := range new {
		if pairs[i] < 0 {
			is = append(is, i)
			add(i, 1)
		}
	}
	if len(was) == 0 || len(is) == 0 {
		return true
	}
	common, names, alike := inCommon(old, new)
	most := func(o, n int) (out int) { // of what either has in common with another one
		for _, i := range was {
			if i != o {
				out = max(out, common(i, n))
			}
		}
		for _, i := range is {
			if i != n {
				out = max(out, common(o, i))
			}
		}
		return out
	}
	for _, g := range groups {
		o, n := g[0], g[1]
		if len(o) == 0 || len(n) == 0 {
			continue
		}
		if len(o) == 1 && len(n) == 1 {
			if common(o[0], n[0]) < most(o[0], n[0]) {
				return false
			}
			pairs[n[0]], paired[o[0]] = o[0], true
			continue
		}
		if len(o) != len(n) { // the others are gone or new
			o, n = nil, nil
			for _, i := range g[0] {
				for _, j := range g[1] {
					if alike(i, j) {
						o, n = append(o, i), append(n, j)
					}
				}
			}
			if len(o) != min(len(g[0]), len(g[1])) || !slices.IsSorted(n) {
				return false
			}
		}
		for i := range o {
			if common(o[i], n[i]) <= most(o[i], n[i]) {
				return false
			}
			pairs[n[i]], paired[o[i]] = o[i], true
		}
	}
	for _, o := range was {
		for _, n := range is {
			if !paired[o] && pairs[n] < 0 && (crossed || names(o, n) > 0) {
				return false
			}
		}
	}
	return true
}

// inCommon compares statements by the words that only one old and one new one have.
// all says how many two of them share, and names how many without numbers, which are
// more often the same by chance. alike says whether these are most of the names or
// all that one of the two has.
func inCommon(old, new []obj.Made) (all, names func(o, n int) int, alike func(o, n int) bool) {
	count := [2]map[string]int{{}, {}}
	var words [2][]map[string]bool // true for a name
	for side, list := range [][]obj.Made{old, new} {
		for _, m := range list {
			has := map[string]bool{}
			for _, w := range strings.Fields(m.Around + " " + m.Text) {
				has[w] = w[0] < '0' || w[0] > '9'
			}
			for w := range has {
				count[side][w]++
			}
			words[side] = append(words[side], has)
		}
	}
	size := func(side, i int) (out int) {
		for w, name := range words[side][i] {
			if name && count[0][w] < 2 && count[1][w] < 2 {
				out++
			}
		}
		return out
	}
	shared := func(numbers bool) func(o, n int) int {
		return func(o, n int) (out int) {
			for w, name := range words[0][o] {
				if _, both := words[1][n][w]; both && (name || numbers) && count[0][w] < 2 && count[1][w] < 2 {
					out++
				}
			}
			return out
		}
	}
	all, names = shared(true), shared(false)
	return all, names, func(o, n int) bool {
		both, a, b := names(o, n), size(0, o), size(1, n)
		return both > 0 && (both == min(a, b) || 2*both > a+b-both)
	}
}
