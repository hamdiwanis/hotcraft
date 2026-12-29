package link

import (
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
// program.
func (p *Program) Call(source string, f *obj.File) (*obj.File, error) {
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
	c := &caller{Program: p, source: source, old: old, new: f, to: map[obj.Label]string{}, used: map[obj.Label]bool{}}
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
	to       map[obj.Label]string
	used     map[obj.Label]bool
	now      []obj.Made
}

// home returns the function in the program that the new one is, and the file that
// has it.
func (c *caller) home(in string) (string, *obj.File) {
	if in == "" {
		return "", c.old
	}
	in = c.new.Reworded(in, c.to)
	has := func(f *obj.File, in string) bool {
		return f.Defs[in] != nil || f.Defs["_"+in] != nil || slices.ContainsFunc(f.Made, func(m obj.Made) bool { return m.In == in && !m.Gone })
	}
	if has(c.old, in) {
		return in, c.old
	}
	was := map[string]bool{}
	for _, m := range c.old.Made {
		if !m.Gone && m.In != "" && m.In != in && path(m.In) == path(in) && !has(c.new, m.In) {
			was[m.In] = true
		}
	}
	if len(was) == 1 { // it has other parameters now
		for n := range was {
			return n, c.old
		}
	}
	for _, src := range slices.Sorted(maps.Keys(c.Objects)) {
		if f := c.Objects[src]; src != c.source && slices.ContainsFunc(f.Made, func(m obj.Made) bool { return m.In == in && !m.Gone }) {
			return in, f
		}
	}
	return in, c.old
}

func (c *caller) group(k obj.Made, list []int) error {
	in, from := c.home(k.In)
	now := in
	if k.In != "" {
		now = c.new.Reworded(k.In, c.to)
	}
	var old, new []obj.Made
	var gone []obj.Made
	for _, m := range from.Made {
		if m.In == in && m.Base == k.Base && m.Func == k.Func {
			if m.Gone {
				gone = append(gone, m)
			} else {
				old = append(old, m)
			}
		}
	}
	for _, i := range list {
		new = append(new, c.new.Made[i])
	}
	pairs, clear := counterparts(old, new)
	if !clear {
		var left []obj.Made
		for i, m := range old {
			if !slices.Contains(pairs, i) && from.Keeps(m) {
				left = append(left, m)
			}
		}
		for i, m := range new {
			if pairs[i] < 0 && c.new.Keeps(m) {
				left = append(left, m)
			}
		}
		if len(left) > 0 && from == c.old {
			what := "the names of variables like " + strings.Replace(k.Base, "#", "…", 1)
			if in != "" {
				what += " in " + in
			}
			return fmt.Errorf(unclearMade, what)
		}
	}
	taken := func(n string) bool {
		return c.used[obj.Label{In: now, Name: n}] || c.used[obj.Label{In: in, Name: n}]
	}
	name := func(i int, n string) {
		c.to[label(new[i])], c.used[obj.Label{In: now, Name: n}] = n, true
		c.now[list[i]].In, c.now[list[i]].Name = now, n
	}
	for i, o := range pairs {
		if o >= 0 {
			name(i, old[o].Name)
		}
	}
	for i, o := range pairs {
		if o >= 0 {
			continue
		}
		is := func(m obj.Made) bool { return m.Text == new[i].Text && m.Around == new[i].Around }
		back := slices.IndexFunc(gone, is)
		if back >= 0 && !slices.ContainsFunc(gone[back+1:], is) {
			name(i, gone[back].Name)
			gone = slices.Delete(gone, back, back+1)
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

// counterparts finds for each new one the place of its counterpart, or -1. It isn't
// clear if some may be the same ones, but nothing says which.
func counterparts(old, new []obj.Made) (pairs []int, clear bool) {
	pairs = slices.Repeat([]int{-1}, len(new))
	paired := make([]bool, len(old))
	pair := func(o, n int) { pairs[n], paired[o] = o, true }
	left := func() (was, is []int) {
		for i := range old {
			if !paired[i] {
				was = append(was, i)
			}
		}
		for i := range new {
			if pairs[i] < 0 {
				is = append(is, i)
			}
		}
		return was, is
	}
	clear = true
	for nth, same := range []func(a, b obj.Made) bool{
		func(a, b obj.Made) bool { return a.Text == b.Text && a.Around == b.Around },
		func(a, b obj.Made) bool { return a.Text == b.Text },
	} {
		was, is := left()
		exact := nth == 0
		for _, i := range is {
			alike := func(list []int, of []obj.Made) (out []int) {
				for _, j := range list {
					if same(of[j], new[i]) {
						out = append(out, j)
					}
				}
				return out
			}
			o, n := alike(was, old), alike(is, new)
			switch {
			case len(o) == len(n) && (exact || len(n) == 1):
				pair(o[slices.Index(n, i)], i)
			case len(o) > 0 && exact:
				clear = false
			}
		}
	}
	was, is := left()
	if !clear || len(was) == 0 || len(is) == 0 {
		return pairs, clear
	}
	if len(was) == 1 && len(is) == 1 {
		for n, o := range pairs {
			if o >= 0 && (o < was[0]) != (n < is[0]) {
				return pairs, false
			}
		}
		pair(was[0], is[0])
		return pairs, true
	}
	like := similar(old, new, was, is)
	last := -1
	for i, o := range was {
		best := 0
		for j := range is {
			if like[i][j] > like[i][best] {
				best = j
			}
		}
		most := 0.1
		for j := range is {
			if j != best {
				most = max(most, like[i][j])
			}
		}
		for other := range was {
			if other != i {
				most = max(most, like[other][best])
			}
		}
		switch {
		case like[i][best] >= 1.5*most && best > last:
			pair(o, is[best])
			last = best
		case len(was) <= len(is):
			return pairs, false
		}
	}
	was, is = left()
	return pairs, len(was) == 0 || len(is) == 0
}

// similar says how much the statements have in common, without what all of them have.
func similar(old, new []obj.Made, was, is []int) [][]float64 {
	count := map[string]int{}
	words := func(m obj.Made) map[string]bool {
		out := map[string]bool{}
		for _, w := range strings.Fields(m.Around + " " + m.Text) {
			out[w] = true
		}
		for w := range out {
			count[w]++
		}
		return out
	}
	var a, b []map[string]bool
	for _, i := range was {
		a = append(a, words(old[i]))
	}
	for _, i := range is {
		b = append(b, words(new[i]))
	}
	out := make([][]float64, len(a))
	for i := range a {
		for j := range b {
			both, all := 0, 0
			for w := range count {
				if count[w] < len(a)+len(b) && (a[i][w] || b[j][w]) {
					if all++; a[i][w] && b[j][w] {
						both++
					}
				}
			}
			out[i] = append(out[i], float64(both)/float64(max(all, 1)))
		}
	}
	return out
}
