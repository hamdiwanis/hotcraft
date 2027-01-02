package link

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/code"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// What a compiler knows about a function in another file, it has from a
// declaration: that it never returns, for example. If a save changes that, the
// callers are compiled again, but old code that runs still relies on it.

// promises has the old code that relies on how a function was declared leave
// before the function gets other code.
func promises(ls []*linker, replaced map[*Known]bool) {
	for _, l := range ls {
		olds := slices.Clone(l.old)
		olds = append(olds, l.retired...)
		for _, c := range l.changes {
			was := l.Objects[c.Source]
			if was == nil || c.New == nil {
				continue
			}
			simple := func(o retired) {
				if s := was.Defs[o.name]; s != nil && s.Atom != nil {
					if throws(was) {
						o.ways = was.Ways(s.Atom)
					}
					if l.unaligned(was, s.Atom, true) {
						o.unaligned = o.calls
					}
				}
				o.calls, o.declared, o.simple = nil, nil, true
				olds = append(olds, o)
			}
			for _, f := range l.funcs {
				if f.source == c.Source && !l.Fitted(c.Source, f.pl.atom.Name()) {
					simple(l.retire(f))
				}
			}
			if !l.Optimised[c.Source] {
				for _, o := range l.goOn(c.Source) {
					simple(o)
				}
			}
			l.open(c, was, olds)
			all := decl.Changed(was.Declared, c.New.Declared)
			if len(all) == 0 {
				continue
			}
			broken := decl.Broken(was.Declared, c.New.Declared)
			for i, o := range olds {
				if o.source != c.Source {
					continue
				}
				more := all
				if o.simple {
					more = broken
				}
				olds[i].promised = maps.Clone(more)
				maps.Copy(olds[i].promised, o.promised)
			}
		}
		olds = slices.DeleteFunc(olds, func(o retired) bool {
			return !o.begun && !o.waits() && len(o.ways)+len(o.unaligned) == 0
		})
		l.patch.commit = append(l.patch.commit, func() { l.old = olds })
		for _, o := range olds {
			changed := ""
			held := !o.simple && slices.ContainsFunc(slices.Sorted(maps.Keys(o.uses)), func(n string) bool {
				changed = n
				return decl.Has(o.declared.Fixed(), n) && l.varies(n, replaced)
			})
			if !held && !slices.ContainsFunc(ls, func(m *linker) bool {
				return slices.ContainsFunc(m.funcs, func(f swap) bool {
					return slices.ContainsFunc(f.pl.atom.Names, func(n *obj.Sym) bool {
						changed = n.Name
						return (n.Global || m == l && f.source == o.source) && (o.uses[n.Name] || o.pointer) && o.relies(n.Name)
					})
				})
			}) {
				continue
			}
			l.vacate(o, changed)
		}
	}
}

// throws reports whether functions of a file can throw exceptions: it's C++.
func throws(f *obj.File) bool {
	for n := range f.Defs {
		if strings.HasPrefix(n, "_Z") || strings.HasPrefix(n, "__Z") {
			return true
		}
	}
	return false
}

// open has unoptimised code leave that isn't prepared for an exception, or for
// a return, of a function in its own file, or doesn't align the stack for it.
// The compiler sees there without any declaration that a function does neither,
// and needs no aligned stack.
func (l *linker) open(c Change, was *obj.File, olds []retired) {
	returns := func(n string) bool {
		s, is := was.Defs[n], c.New.Defs[n]
		return s != nil && s.Atom != nil && s.Atom.Fitted && was.Stays(s.Atom) && is != nil && is.Atom != nil && !c.New.Stays(is.Atom)
	}
	own := func(n string) bool { return l.Globals[n] != nil }
	throws := func(n string) bool {
		if defines(was, n) && !slices.ContainsFunc(append([]*linker{l}, l.peers...), func(m *linker) bool {
			return slices.ContainsFunc(m.changes, func(o Change) bool { return o.New != nil && defines(o.New, n) })
		}) {
			return false // nothing calls it any more but old code
		}
		return more(throwers(c.New, n, own), throwers(was, n, own))
	}
	for _, o := range olds {
		if !o.simple || o.source != c.Source {
			continue
		}
		var now map[string]obj.Way
		s := c.New.Defs[o.name]
		if s != nil && s.Atom != nil {
			now = c.New.Ways(s.Atom)
		}
		changed := ""
		if slices.ContainsFunc(l.funcs, func(f swap) bool {
			return f.source == o.source && slices.ContainsFunc(f.pl.atom.Names, func(n *obj.Sym) bool {
				changed = n.Name
				return o.unaligned[n.Name]
			})
		}) && (s == nil || s.Atom == nil || !l.unaligned(c.New, s.Atom, false)) {
			l.vacate(o, changed)
			continue
		}
		for n, w := range o.ways {
			if returns(n) || lacks(o.name, w, now[n]) && throws(n) {
				l.vacate(o, n)
				break
			}
		}
	}
}

// unaligned reports whether unoptimised code calls something without aligning
// the stack. gcc does that if nothing that it calls needs an aligned one. The
// answer is unknown for code that nobody can read.
func (l *linker) unaligned(f *obj.File, a *obj.Atom, unknown bool) bool {
	if l.JumpSize == 4 || f.Outside(a) {
		return false
	}
	c, err := code.Read("amd64", a.Data, nil)
	if err != nil {
		return unknown
	}
	return c.Loose
}

// lacks reports whether code can do less about an exception than its new form.
// What main doesn't catch ends the program in any case. now is 0 if the new
// code doesn't have that call.
func lacks(name string, was, now obj.Way) bool {
	switch {
	case (was|now)&obj.Unclear != 0:
		return true
	case strings.TrimLeft(name, "_") == "main":
		return now&obj.Caught&^was != 0
	}
	return now == 0 || now&(obj.Caught|obj.Cleaned)&^was != 0 || was&obj.Ends&^now != 0
}

// harmless matches what the C++ library's streams and new are: they only throw
// if the program wants that, or if there is no memory.
var harmless = regexp.MustCompile(`^_?_Z(NSo|Stls|St4(cout|cerr|clog|endl)|St5flush|St16__ostream_insert|n[wa]|d[la])`)

func more(now, was map[string]bool) bool {
	for t := range now {
		if !was[t] {
			return true
		}
	}
	return false
}

// throwers lists where exceptions from a function can begin, as far as its file
// shows: functions of other files, and "" for what a pointer leads to. own says
// which C functions are the program's.
func throwers(f *obj.File, name string, own func(string) bool) map[string]bool {
	out, seen := map[string]bool{}, map[string]bool{name: true}
	for todo := []string{name}; len(todo) > 0; {
		n := todo[0]
		todo = todo[1:]
		if s := f.Defs[n]; s != nil && s.Atom != nil {
			if s.Atom.Kind != obj.Text {
				continue
			}
			names, pointer := references(f, s.Atom)
			if pointer {
				out[""] = true
			}
			for n := range names {
				if !seen[n] {
					seen[n] = true
					todo = append(todo, n)
				}
			}
			continue
		}
		bare := strings.TrimLeft(n, "_")
		if bare == "cxa_throw" || bare == "cxa_rethrow" || own(n) || strings.HasPrefix(bare, "Z") && !harmless.MatchString(n) {
			out[n] = true
		}
	}
	return out
}

func (o retired) relies(symbol string) bool { return decl.Has(o.promised, symbol) }

// references returns what a function and its parts refer to, and whether they
// call what a pointer leads to.
func references(f *obj.File, a *obj.Atom) (names map[string]bool, pointer bool) {
	names = map[string]bool{}
	var add func(a *obj.Atom)
	add = func(a *obj.Atom) {
		for _, r := range a.Relocs {
			switch t := r.Sym.Atom; {
			case t == nil:
				names[r.Sym.Name] = true
			case t.Kind == obj.Text && obj.IsPart(t.Name()) && !names[t.Name()]:
				names[t.Name()] = true
				add(t)
			case t.Kind == obj.Text:
				for _, n := range t.Names {
					names[n.Name] = true
				}
			}
		}
	}
	add(a)
	return names, f.Leads(a)
}
