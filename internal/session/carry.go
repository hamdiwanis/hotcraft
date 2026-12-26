package session

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// stillTime is how long threads get to leave functions that use an old layout.
const stillTime = time.Second

// carry is what a save changes about types whose objects the program carries
// over itself, with HOTCRAFT_CARRIES and its hooks.
type carry struct {
	types map[string]bool // with a new layout, or new virtual functions
	names []string        // of those that the program declares
	fresh map[*part][]*obj.Atom
	notes []string
}

// carry finds these types, and the reasons why that can't be done.
func (s *Session) carry(todo []*part) (c carry, reasons []string) {
	c = carry{types: map[string]bool{}, fresh: map[*part][]*obj.Atom{}}
	old, new := map[*part]layout.Types{}, map[*part]layout.Types{}
	for _, p := range s.parts() {
		old[p], new[p] = p.types, p.types
	}
	for _, p := range todo {
		if p.used {
			new[p] = p.next.types
		}
	}
	was, now := carries(old), carries(new)
	if len(now) == 0 {
		return c, nil
	}

	changed := map[string]bool{}
	for _, p := range todo {
		for _, n := range layout.Changed(p.types, p.next.types) {
			changed[n] = true
		}
	}
	class := changedClasses(todo)
	for _, n := range class {
		changed[n] = true
	}
	for n := range changed {
		if now[n] && !was[n] {
			c.types[n] = true
			reasons = append(reasons, n+" changed, but its HOTCRAFT_CARRIES is new: add that first, in a save of its own")
		} else if now[n] {
			c.types[n] = true
			c.names = append(c.names, n)
		}
	}
	slices.Sort(c.names)
	for n := range changed {
		if slices.ContainsFunc(c.names, func(t string) bool { return holds(n, t) }) {
			c.types[n] = true
		}
	}
	if len(c.names) == 0 {
		return c, reasons
	}
	for _, n := range c.names {
		if a, b := s.unlike(n, old); a != "" {
			reasons = append(reasons, fmt.Sprintf("%s is not the same type in %s and %s", n, a, b))
		} else if a, b := s.unlike(n, new); a != "" {
			reasons = append(reasons, fmt.Sprintf("%s would not be the same type in %s and %s", n, a, b))
		}
	}

	var moved []string
	for _, p := range todo {
		u, f := p.unit, p.next.file
		for a, n := range class {
			if a := f.Defs[a]; a != nil && a.Atom != nil && c.types[n] {
				c.fresh[p] = append(c.fresh[p], a.Atom)
			}
		}
		for n, t := range p.next.types {
			symbol, ok := strings.CutPrefix(n, "object ")
			if !ok || !c.types[t] {
				continue
			}
			a := variable(f, symbol)
			if a == nil || a.Kind == obj.TLS {
				reasons = append(reasons, fmt.Sprintf("%s changed, and %s can't be moved", t, strings.TrimPrefix(symbol, "?")))
				continue
			}
			c.fresh[p] = append(c.fresh[p], a)
			if g := f.Defs[strings.Replace(symbol, "_Z", "_ZGV", 1)]; g != nil && g.Atom != nil && g.Name != symbol {
				c.fresh[p] = append(c.fresh[p], g.Atom) // it says whether the variable was constructed
			}
			if !slices.Contains(moved, symbol) {
				moved = append(moved, symbol)
			}
		}
		o := u.Optimised()
		if u.optimised != nil {
			o = u.optimised.Optimised()
		}
		if o != "" {
			reasons = append(reasons, fmt.Sprintf("%s changed, and %s is built with %s", c.names[0], u.Source, o))
		}
	}
	reasons = append(reasons, s.stale(todo, c)...)
	for _, a := range []struct {
		missing bool
		what    string
	}{
		{!s.framed(), "a call of hotcraft_frame()"},
		{!s.rebuilds(todo), "a HOTCRAFT_AFTER_PATCH"},
	} {
		if a.missing {
			reasons = append(reasons, c.names[0]+" changed, and to carry it over the program needs "+a.what)
		}
	}
	c.notes = []string{"the program carries over " + strings.Join(c.names, ", ")}
	if moved = demangle(moved); len(moved) > 0 {
		slices.Sort(moved)
		c.notes[0] += "; new memory for " + strings.Join(moved, ", ")
	}
	virtual := slices.DeleteFunc(slices.Sorted(maps.Values(class)), func(n string) bool { return !now[n] })
	if len(virtual) > 0 {
		c.notes = append(c.notes, fmt.Sprintf("the virtual functions of %s changed: an object that the hooks didn't make again can crash the program", strings.Join(virtual, ", ")))
	}
	return c, reasons
}

// stale refuses if the program may still call a function that was removed, now
// or before, and that may use the old layout.
func (s *Session) stale(todo []*part, c carry) (reasons []string) {
	held := map[string][]string{}
	for _, m := range s.modules() {
		var changes []link.Change
		for _, p := range todo {
			if p.in == m {
				changes = append(changes, link.Change{Source: p.unit.Source, New: p.next.file, Fresh: c.fresh[p]})
			}
		}
		for _, g := range m.prog.Held(changes) {
			for _, n := range c.names {
				if p := m.parts[g.Source]; p != nil && p.types[n] != "" && !slices.Contains(held[n], g.Name) {
					held[n] = append(held[n], g.Name)
				}
			}
		}
	}
	for n, names := range held {
		if len(names) > 4 {
			names = append(names[:3], fmt.Sprintf("%d more", len(names)-3))
		}
		reasons = append(reasons, fmt.Sprintf("%s changed, and the program may still have a pointer to a function that was removed: %s", n, strings.Join(names, ", ")))
	}
	slices.Sort(reasons)
	return reasons
}

func carries(program map[*part]layout.Types) map[string]bool {
	out := map[string]bool{}
	for _, t := range program {
		for n := range t {
			if n, ok := strings.CutPrefix(n, "carries "); ok {
				out[n] = true
			}
		}
	}
	return out
}

// unlike names two files in which a type has different layouts, if there are
// any. The hooks of one can't know about the other's objects.
func (s *Session) unlike(name string, program map[*part]layout.Types) (string, string) {
	var first *part
	for _, p := range s.parts() {
		if l := program[p][name]; l == "" {
			continue
		} else if first == nil {
			first = p
		} else if program[first][name] != l {
			a, b := filepath.Base(first.unit.Source), filepath.Base(p.unit.Source)
			if a == b {
				a, b = a+" ("+first.in.name()+")", b+" ("+p.in.name()+")"
			}
			return a, b
		}
	}
	return "", ""
}

// holds reports whether a type is one of the standard library's for objects of
// type t: a list's node, a pair. The program doesn't know these by name.
func holds(name, t string) bool {
	if !strings.HasPrefix(name, "std::") && !strings.HasPrefix(name, "__gnu_cxx::") {
		return false
	}
	_, args, _ := strings.Cut(name, "<")
	ok, _ := regexp.MatchString(`(^|[^\w:])`+regexp.QuoteMeta(t)+`($|[^\w:])`, args)
	return ok
}

// changedClasses returns the classes with other virtual functions than before,
// by the symbols of their tables.
func changedClasses(todo []*part) map[string]string {
	var tables []string
	for _, p := range todo {
		f, old := p.next.file, p.in.prog.Objects[p.unit.Source]
		for _, a := range f.Atoms {
			if n := a.Name(); obj.IsVTable(n) && old != nil && old.Defs[n] != nil && old.Defs[n].Atom != nil && !slices.Contains(tables, n) &&
				old.Fingerprint(old.Defs[n].Atom) != f.Fingerprint(a) {
				tables = append(tables, n)
			}
		}
	}
	out := map[string]string{}
	for i, n := range demangle(tables) {
		if n, ok := strings.CutPrefix(n, "vtable for "); ok {
			out[tables[i]] = n
		}
	}
	return out
}

// variable returns the variable that a symbol names.
func variable(f *obj.File, symbol string) *obj.Atom {
	if d := f.Defs[symbol]; d != nil {
		return d.Atom
	}
	for _, d := range f.Defs {
		if d.Raw == symbol {
			return d.Atom
		}
	}
	return nil
}

// rebuilds reports whether the program has a hook that can make objects again.
func (s *Session) rebuilds(todo []*part) bool {
	return slices.ContainsFunc(s.parts(), func(p *part) bool {
		f := p.in.prog.Objects[p.unit.Source]
		if slices.Contains(todo, p) {
			f = p.next.file
		}
		return len(hooksIn(f, after)) > 0
	})
}

// oldCode is what may use the old layout of the types that are carried over:
// all code that this patch or an earlier one replaced.
type oldCode struct {
	agent.Avoid
	names []string
}

// oldCode fails if a thread is in it.
func (s *Session) oldCode(patches []*link.Patch, c carry) (*oldCode, error) {
	if len(c.types) == 0 {
		return nil, nil
	}
	if len(s.stopped) > 0 {
		return nil, &link.Restart{Reasons: []string{"a layout changed, and a thread waits after a crash"}}
	}
	a := &oldCode{Avoid: agent.Avoid{Moment: s.hooks.moment, Own: s.text()}}
	add := func(name string, spans ...[2]uint64) {
		for _, o := range spans {
			a.Old = append(a.Old, o)
			a.names = append(a.names, name)
		}
	}
	copied := func(name string, v *body) {
		add(name, v.spans()...)
		if v.stub != 0 { // calls that are about to begin
			add(name, [2]uint64{v.stub - 1, v.stub + link.MarkSize}, [2]uint64{v.at - 1, v.at})
		}
	}
	for _, f := range s.replaced {
		for _, o := range f.old {
			copied(f.name, o.body)
		}
	}
	for _, o := range s.calls.code {
		add("a function that was watched", [2]uint64{o.from, o.to}) // about to go on in it
	}
	for _, p := range patches {
		for _, r := range p.Redirects {
			f := s.replaced[r.At]
			if f.live.at == r.At && r.Size == 0 {
				return nil, &link.Restart{Reasons: []string{"a layout changed, and the program doesn't say where " + r.Name + " ends"}}
			}
			for _, v := range append([]*body{f.live}, f.moved...) {
				copied(r.Name, v)
			}
		}
	}
	for _, p := range s.parts() {
		if u := p.unit; u.Optimised() != "" || u.optimised != nil || u.frameless() {
			continue
		}
		for _, k := range p.in.prog.Functions(p.unit.Source) {
			spans := [][2]uint64{{k.Addr, k.Addr + k.Size}}
			if f := s.replaced[k.Addr]; f != nil {
				spans = nil
				copies := append([]*body{f.live}, f.moved...)
				for _, o := range f.old {
					copies = append(copies, o.body)
				}
				for _, v := range copies {
					spans = append(spans, v.spans()...)
					if !v.optimised {
						a.Frames = append(a.Frames, v.spans()...)
					}
				}
			} else if !p.in.prog.Fitted(p.unit.Source, k.Names[0].Name) {
				a.Frames = append(a.Frames, spans...)
			}
			if k.Addr == s.main() {
				a.Main = spans
			}
		}
	}
	slices.SortFunc(a.Frames, func(x, y [2]uint64) int { return int(int64(x[0] - y[0])) })
	_, err := without(a, func(old *agent.Avoid) (time.Duration, error) {
		return s.rewrite(agent.Code{}, old)
	})
	return a, err
}

// without calls redirect until no thread uses old code.
func without(old *oldCode, redirect func(*agent.Avoid) (time.Duration, error)) (time.Duration, error) {
	for end := time.Now().Add(stillTime); ; time.Sleep(2 * time.Millisecond) {
		d, err := redirect(&old.Avoid)
		var b *agent.Busy
		if errors.Is(err, agent.ErrStacks) {
			return 0, &link.Restart{Reasons: []string{"a layout changed, and " + err.Error()}}
		} else if !errors.As(err, &b) {
			return d, err
		}
		if !b.Held && time.Now().Before(end) {
			continue
		}
		where := "an unknown function"
		if b.Which >= 0 && b.Which < len(old.names) {
			where = old.names[b.Which]
		}
		return 0, &link.Restart{Reasons: []string{"a layout changed, and code that may use the old one is still running: " + demangle([]string{where})[0]}}
	}
}
