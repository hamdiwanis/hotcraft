package partial

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type object struct {
	path   string
	source string   // "" if compile_commands.json doesn't have it
	syms   *symbols // of the latest build that has it, or nil
	fresh  bool     // syms is what the source has now
	lazy   bool     // a member of a library: only linked if another file needs it
}

func (o *object) look() {
	o.syms = nil
	if fi, err := os.Stat(o.path); err == nil {
		if src, err := os.Stat(o.source); err == nil && src.ModTime().After(fi.ModTime()) && !o.lazy {
			return // it may do something else at startup now
		}
		o.syms, _ = read(o.path, !o.lazy)
	}
}

type plan struct {
	need   []*object
	tests  []*object // left out: they are other tests
	open   []string  // symbols that no known file defines
	unsure []*object // left out, and never compiled
	in     map[*object]bool
	asked  map[string]bool // what they use
	defs   map[string]bool // what the needed files define; true if replaceable
}

// The system's libraries use these too, if a program defines them.
var replaces = []string{"malloc", "calloc", "realloc", "free", "memalign", "aligned_alloc", "posix_memalign", "_Znw", "_Zna", "_Zdl", "_Zda"}

// makePlan does what a linker does, but leaves out objects that make no difference.
func makePlan(test *object, all []*object, roots []string) *plan {
	p := &plan{in: map[*object]bool{}, defs: map[string]bool{}, asked: map[string]bool{}}
	first := map[string]*object{}
	for _, lazy := range []bool{false, true} {
		for _, o := range all {
			if o.syms == nil || o.lazy != lazy {
				continue
			}
			for d := range o.syms.defs {
				if first[d] == nil {
					first[d] = o
				}
			}
		}
	}
	missing := slices.Clone(roots)
	add := func(o *object) {
		if p.in[o] {
			return
		}
		p.in[o] = true
		if o.syms == nil {
			return
		}
		for d, weak := range o.syms.defs {
			if was, ok := p.defs[d]; !ok || was {
				p.defs[d] = weak
			}
		}
		missing = append(missing, o.syms.needs...)
	}
	add(test)
	for changed := true; changed; {
		for len(missing) > 0 {
			n := missing[len(missing)-1]
			missing = missing[:len(missing)-1]
			if _, ok := p.defs[n]; ok || p.asked[n] {
				continue
			}
			if p.asked[n] = true; first[n] != nil {
				add(first[n])
			}
		}
		changed = false
		for _, o := range all {
			if !o.lazy && !p.in[o] && p.matters(o, test) {
				add(o)
				changed = true
			}
		}
	}
	for _, o := range all {
		switch {
		case p.in[o]:
			p.need = append(p.need, o)
		case o.syms == nil:
			p.unsure = append(p.unsure, o)
		case len(o.syms.calls) > 0:
			p.tests = append(p.tests, o)
		}
	}
	for n := range p.asked {
		if _, ok := p.defs[n]; !ok {
			p.open = append(p.open, n)
		}
	}
	slices.Sort(p.open)
	return p
}

// matters reports whether the program would do something else without a file.
func (p *plan) matters(o, test *object) bool {
	if o.syms == nil || o.syms.wild {
		return true
	}
	for d, weak := range o.syms.defs {
		if other, ok := p.defs[d]; ok && other && !weak {
			return true
		}
		if n := strings.TrimPrefix(d, "_"); !weak && slices.ContainsFunc(replaces, func(r string) bool {
			return n == r || d == r || r[0] == '_' && (strings.HasPrefix(d, r) || strings.HasPrefix(n, r))
		}) {
			return true
		}
	}
	if slices.ContainsFunc(o.syms.shares, func(v string) bool { _, ok := p.defs[v]; return ok }) ||
		slices.ContainsFunc(o.syms.sets, func(v string) bool { return p.asked[v] }) {
		return true
	}
	// A home-made test framework has no known name.
	similar := test.syms != nil && filepath.Dir(o.source) == filepath.Dir(test.source)
	return slices.ContainsFunc(o.syms.calls, func(c string) bool {
		return !registers(c) && !(similar && slices.Contains(test.syms.calls, c))
	})
}

// registers reports whether a test framework calls a function to register a test.
func registers(name string) bool {
	n := strings.TrimPrefix(strings.TrimPrefix(name, "_"), "_")
	n = strings.Replace(n, "ZNK", "ZN", 1)
	return slices.ContainsFunc([]string{"ZN7testing", "ZN5Catch", "ZN7doctest", "ZN5boost9unit_test"}, func(p string) bool { return strings.HasPrefix(n, p) }) &&
		!slices.ContainsFunc([]string{"AddEnvironment", "istener", "eporter", "global_"}, func(w string) bool { return strings.Contains(n, w) })
}
