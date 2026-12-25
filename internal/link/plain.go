package link

import (
	"maps"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// plain is what a file was like before its functions were replaced by ones
// that aren't optimised.
type plain struct {
	object  *obj.File
	locals  map[string]*Known
	globals map[string]*Known
	half    map[string]bool // variables that the program never read, so what was written to them is lost
	fixed   map[string]bool // variables that nothing wrote; true if they are in read-only memory
}

// Plain reports whether a file runs without optimisation for now.
func (p *Program) Plain(source string) bool { return p.plain[source] != nil }

// Deoptimize replaces the functions of an optimised file by those of an
// unoptimised compile of the same source. relies says which of the old ones
// were fitted to registers or to a stack that the functions they call leave
// alone: they must not be running.
//
// Only functions that others can call from outside are redirected. How the
// rest is called is up to the compiler, and just old code that still runs
// calls the old ones.
func (p *Program) Deoptimize(source string, f *obj.File, relies func(name string) bool) (*Patch, error) {
	old := p.Objects[source]
	changes := []Change{{Source: source, New: f}}
	l := p.linker()
	l.objects[source] = f
	if why := p.Foreign[source]; why != "" {
		return nil, &Restart{Reasons: []string{why}}
	}
	if p.Locals[source] == nil {
		p.Locals[source] = map[string]*Known{}
	}
	for _, n := range slices.Sorted(maps.Keys(old.Defs)) {
		if of, _ := obj.Coroutine(n); of != "" && old.Defs[n].Atom != nil {
			l.reason("%s is a coroutine, and a suspended one would go on with other code", of)
			break
		}
	}
	was := &plain{object: old, locals: maps.Clone(p.Locals[source]), globals: map[string]*Known{}, half: map[string]bool{}, fixed: map[string]bool{}}
	l.exposed(old, f, was)

	var funcs []swap
	own := map[string]*Known{}
	replaced := map[*Known]bool{}
	for _, a := range f.Atoms {
		if a.Name() == "" || a.Kind == obj.Text && (obj.IsStartup(a.Name()) || obj.IsPart(a.Name())) {
			continue
		}
		k := p.find(source, a)
		if k == nil {
			continue
		}
		fp, n := f.Fingerprint(a), a.Names[0]
		if n.Global {
			c := *k
			was.globals[n.Name] = &c
		} else {
			c := *k
			was.locals[n.Name] = &c
		}
		switch {
		case a.Kind == obj.ROData:
			continue
		case a.Kind == obj.Text && !n.Global && !p.taken[source][n.Name]:
			own[n.Name] = k
			continue
		case a.Kind == obj.Text && p.entry(source, k, n.Name) != "":
			l.patch.Stay = append(l.patch.Stay, n.Name)
		case a.Kind == obj.Text:
			replaced[k] = true
			funcs = append(funcs, swap{k, l.load(f, source, a), source})
		}
		l.patch.commit = append(l.patch.commit, func() { k.FP = fp })
	}
	for n := range p.taken[source] {
		if s := f.Defs[n]; old.Defs[n] != nil && !old.Defs[n].Global && (s == nil || s.Atom == nil) {
			l.reason("the program may have a pointer to %s, which has no unoptimised form", n)
		}
	}

	// Whatever is on a stack now goes on optimised. It can hold a copy of
	// every function that it calls in the source.
	var olds []retired
	for _, a := range old.Atoms {
		n := a.Name()
		if a.Kind != obj.Text || n == "" || obj.IsPart(n) || obj.IsStartup(n) || p.find(source, a) == nil {
			continue
		}
		this := swap{p.find(source, a), &place{atom: a}, source}
		o := l.retire(this)
		o.plain = true
		if o.calls == nil {
			o.calls = map[string]bool{}
		}
		relied := relies(n) && slices.ContainsFunc(slices.Collect(maps.Keys(o.calls)), func(c string) bool { return replaced[p.known(source, c)] })
		if relied || replaced[this.k] && l.again(this) {
			l.patch.Avoid = append(l.patch.Avoid, o.spans...)
		}
		name, _, _ := strings.Cut(n, ".")
		if s := f.Defs[name]; s != nil && s.Atom != nil {
			maps.Copy(o.calls, calledBy(f, s.Atom))
		}
		olds = append(olds, o)
	}

	for n := range own {
		delete(p.Locals[source], n)
	}
	patch, err := l.finish(changes, funcs)
	maps.Copy(p.Locals[source], own)
	if err != nil {
		return nil, err
	}
	forget := func() {
		for n := range own {
			delete(p.Locals[source], n)
		}
	}
	patch.commit = append([]func(){forget}, patch.commit...)
	patch.commit = append(patch.commit, func() {
		p.old = append(p.old, olds...)
		p.Optimised[source] = false
		if p.plain == nil {
			p.plain = map[string]*plain{}
		}
		p.plain[source] = was
	})
	return patch, nil
}

// exposed looks at the variables that the optimised file has no copy of, or
// has in another form.
func (l *linker) exposed(old, f *obj.File, was *plain) {
	for _, n := range slices.Sorted(maps.Keys(f.Vars)) {
		is, before := f.Vars[n], old.Vars[n]
		s := f.Memory(n)
		if !obj.Stored(is) || s == nil || s.Atom == nil {
			continue
		}
		read, written := f.Uses(s.Atom)
		if d := old.Defs[s.Name]; d != nil && d.Atom != nil && d.Atom.Kind == obj.ROData && s.Atom.Kind != obj.ROData {
			if was.fixed[s.Name] = true; written {
				l.reason("the variable %s is a constant in the program, and the new code changes it", n)
			}
			continue
		}
		switch {
		case is == before || before == obj.Constant || s.Global:
		case obj.Stored(before):
			l.reason("the optimised program keeps the variable %s in another form", n)
		case read && written:
			l.reason("the optimised program has no copy of the variable %s, so its value is lost", n)
		case written:
			was.half[s.Name] = true
		default:
			was.fixed[s.Name] = false
		}
	}
}

// lostHalf refuses to read a variable whose writes the program left out, and to
// change one that is in read-only memory. Old code that still runs doesn't look
// at a variable that nothing wrote.
func (l *linker) lostHalf(changes []Change) {
	for _, c := range changes {
		p := l.plain[c.Source]
		if p == nil {
			continue
		}
		for _, n := range slices.Sorted(maps.Keys(c.New.Defs)) {
			s := c.New.Defs[n]
			readOnly, fixed := p.fixed[n]
			if !p.half[n] && !fixed || s.Atom == nil {
				continue
			}
			read, written := c.New.Uses(s.Atom)
			if p.half[n] && read {
				l.reason("the optimised program had no copy of the variable %s, so its value is lost", n)
			}
			if readOnly && written {
				l.reason("the variable %s is a constant in the program, and the new code changes it", n)
			} else if fixed && written {
				for _, o := range l.old {
					if o.plain && o.source == c.Source {
						l.patch.Avoid = append(l.patch.Avoid, o.spans...)
					}
				}
			}
		}
	}
}

// Optimize puts a file back. f is an optimised compile of its source as it is
// now: what was edited meanwhile gets new code, the rest its old one.
func (p *Program) Optimize(source string, f *obj.File) (*Patch, error) {
	was, now := p.plain[source], p.Objects[source]
	locals, globals := maps.Clone(was.locals), map[string]*Known{}
	object := *was.object
	object.Vars = maps.Clone(now.Vars)
	maps.Copy(object.Vars, was.object.Vars)
	for n, s := range now.Defs { // what was added since
		if k := p.Locals[source][n]; k != nil && locals[n] == nil && s.Atom != nil && s.Atom.Kind != obj.Text {
			locals[n] = k
		}
	}
	back := map[*Known]string{}
	for n, k := range was.globals {
		is, s := p.Globals[n], now.Defs[n]
		if is == nil || s != nil && s.Atom != nil && is.FP != now.Fingerprint(s.Atom) {
			continue // another file has replaced it since
		}
		globals[n] = k
		if is.jumps {
			back[k] = n
		}
	}
	for n, k := range was.locals {
		if is := p.Locals[source][n]; is != nil && is.jumps && is.Addr == k.Addr {
			back[k] = n
		}
	}

	state := func(o *obj.File, l map[string]*Known, optimised bool, pl *plain) {
		p.Objects[source], p.Locals[source], p.Optimised[source] = o, l, optimised
		if p.plain[source] = pl; pl == nil {
			delete(p.plain, source)
		}
		for n, k := range globals {
			globals[n], p.Globals[n] = p.Globals[n], k
		}
	}
	before, old := p.Locals[source], p.old
	state(&object, locals, true, nil)
	p.old = slices.DeleteFunc(slices.Clone(old), func(o retired) bool { return o.plain && o.source == source })
	then := p.old
	patch, err := p.Link([]Change{{Source: source, New: f}})
	state(now, before, false, was)
	p.old = old
	if err != nil {
		return nil, err
	}
	again := map[uint64]bool{}
	for _, r := range patch.Redirects {
		again[r.At] = true
	}
	for k, n := range back {
		if again[k.Addr] {
			continue
		}
		again[k.Addr] = true
		if k.jumps {
			patch.Redirects = append(patch.Redirects, Redirect{At: k.Addr, To: k.spans[0].From, Size: k.Size, Body: k.spans[0].From, ToSize: k.spans[0].To - k.spans[0].From, Name: k.spans[0].Name})
		} else {
			patch.Originals = append(patch.Originals, Redirect{At: k.Addr, Size: k.Size, Name: n})
		}
	}
	patch.commit = append([]func(){func() {
		state(&object, locals, true, nil)
		p.old = then
	}}, patch.commit...)
	return patch, nil
}
