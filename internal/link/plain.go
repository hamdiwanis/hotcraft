package link

import (
	"maps"
	"path/filepath"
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
	ran     map[string]bool // what ran to set up its globals
	unnamed []string        // the lambdas and other types without a name in the unoptimised file
}

// Plain reports whether a file runs without optimisation for now.
func (p *Program) Plain(source string) bool { return p.plain[source] != nil }

// Deoptimize replaces the functions of an optimised file by those of an
// unoptimised compile of the same source, in all modules that have it.
//
// Only functions that others can call from outside are redirected. How the
// rest is called is up to the compiler, and just old code that still runs
// calls the old ones.
func Deoptimize(parts []Part) ([]*Patch, error) {
	return roomy(func() ([]*Patch, error) { return unoptimise(parts) })
}

func unoptimise(parts []Part) ([]*Patch, error) {
	ls := linkers(parts)
	var show []func()
	for _, l := range ls {
		for _, c := range l.changes {
			show = append(show, l.deoptimize(c))
		}
	}
	follow(ls)
	out, err := finish(ls)
	for _, f := range show {
		f()
	}
	return out, err
}

// deoptimize hides the functions that only the file itself calls, so that the
// new code gets its own. The result undoes that.
func (l *linker) deoptimize(c Change) (show func()) {
	p, source, f := l.Program, c.Source, c.New
	old := p.Objects[source]
	if why := p.Foreign[source]; why != "" {
		l.reason("%s", why)
		return func() {}
	}
	if p.Locals[source] == nil {
		p.Locals[source] = map[string]*Known{}
	}
	for _, n := range slices.Sorted(maps.Keys(old.Defs)) {
		if of, _ := obj.Coroutine(n); of != "" && old.Defs[n].Atom != nil {
			l.reason("%s is a coroutine, and a suspended one would go on with other code", obj.Begins(of))
			break
		}
	}
	for _, o := range p.old {
		if of, _ := obj.Coroutine(o.name); o.begun && o.source == source {
			l.reason("%s is a coroutine, and a suspended one would go on with other code", obj.Begins(of))
		}
	}
	for _, n := range slices.Sorted(maps.Keys(old.Lambdas)) {
		is, ok := f.Lambdas[n]
		if was := old.Lambdas[n]; ok && (is.Line != was.Line || is.Column != was.Column || is.Captures != was.Captures) {
			l.reason("the compiler gives the lambda %s another number without optimisation", n)
		}
	}
	was := &plain{unnamed: unnamed(f), object: old, ran: p.ran[source], locals: maps.Clone(p.Locals[source]), globals: map[string]*Known{}, half: map[string]bool{}, fixed: map[string]bool{}}
	l.exposed(old, f, was)

	own := map[string]*Known{}
	hide := func() {
		for n := range own {
			delete(p.Locals[source], n)
		}
	}
	l.patch.commit = append(l.patch.commit, hide)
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
		for _, n := range a.Names {
			t, to := p.table(source, n.Global), was.locals
			if n.Global {
				to = was.globals
			}
			if k := t[n.Name]; k != nil {
				c := *k
				to[n.Name] = &c
			}
		}
		switch {
		case a.Kind == obj.ROData:
			continue
		case a.Kind == obj.Text && !n.Global && !p.taken[source][n.Name]:
			own[n.Name] = k
			continue
		case a.Kind == obj.Text && p.Entry(source, k, n.Name) != "":
			l.patch.Stay = append(l.patch.Stay, n.Name)
		case a.Kind == obj.Text:
			replaced[k] = true
			l.funcs = append(l.funcs, swap{k, l.load(f, source, a), source})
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
		relied := (c.Relies(n) || l.leans(source, n, this.k)) && slices.ContainsFunc(slices.Collect(maps.Keys(o.calls)), func(c string) bool { return replaced[p.known(source, c)] })
		if relied || replaced[this.k] && l.again(this) {
			l.patch.Avoid = append(l.patch.Avoid, o.spans...)
		}
		name, _, _ := strings.Cut(n, ".")
		if s := f.Defs[name]; s != nil && s.Atom != nil {
			maps.Copy(o.calls, calledBy(f, s.Atom))
		}
		olds = append(olds, o)
	}
	l.patch.commit = append(l.patch.commit, func() {
		p.old = append(p.old, olds...)
		p.Optimised[source] = false
		if p.plain == nil {
			p.plain = map[string]*plain{}
		}
		p.plain[source], p.ran[source] = was, runs(f)
	})
	hide()
	return func() { maps.Copy(p.Locals[source], own) }
}

// exposed looks at the variables that the optimised file has no copy of, or
// has in another form.
func (l *linker) exposed(old, f *obj.File, was *plain) {
	if slices.ContainsFunc(append(slices.Clone(old.Atoms), f.Atoms...), hidden) {
		l.reason("%s", nameless)
	}
	l.patch.commit = append(l.patch.commit, func() { f.Remember(old) })
	for _, n := range slices.Sorted(maps.Keys(f.Vars)) {
		key, _ := old.Lookup(n)
		is, before := f.Vars[n], old.Vars[key]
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

// Optimize puts a file back, in all modules that have it. New is an optimised
// compile of its source as it is now: what was edited meanwhile gets new code,
// the rest its old one.
func Optimize(parts []Part) ([]*Patch, error) {
	was := make([]*former, len(parts))
	for _, p := range parts {
		for _, c := range p.Changes {
			if f := p.Objects[c.Source]; f != f.Unnumbered() || !slices.Equal(unnamed(f), p.plain[c.Source].unnamed) {
				return nil, &Restart{Reasons: []string{"a lambda was added, removed or moved since " + filepath.Base(c.Source) + " runs without optimisation, and the program may still use the ones from before"}}
			}
		}
	}
	for i, p := range parts {
		for _, c := range p.Changes {
			was[i] = p.former(c.Source)
			was[i].set()
		}
	}
	out, err := Link(parts)
	for _, f := range was {
		if f != nil {
			f.unset()
		}
	}
	if err != nil {
		return nil, err
	}
	for i, f := range was {
		if len(out[i].Inits) > 0 {
			return nil, &Restart{Reasons: []string{startupChanged}}
		}
		if f != nil {
			f.back(out[i])
		}
	}
	return out, nil
}

// unnamed lists a file's types without a name, with the program's numbers.
func unnamed(f *obj.File) []string {
	types, _ := f.Unnamed()
	return slices.Sorted(maps.Keys(types))
}

// former is what a file was like before Deoptimize.
type former struct {
	source     string
	set, unset func()
	jumps      map[*Known]string // functions that are redirected now
}

func (p *Program) former(source string) *former {
	was, now := p.plain[source], p.Objects[source]
	locals, globals := maps.Clone(was.locals), map[string]*Known{}
	object := *was.object
	object.Vars, object.Rows, object.Temps = maps.Clone(now.Vars), now.Rows, now.Temps
	maps.Copy(object.Vars, was.object.Vars)
	for n, s := range now.Defs { // what was added since
		if k := p.Locals[source][n]; k != nil && locals[n] == nil && s.Atom != nil && s.Atom.Kind != obj.Text {
			locals[n] = k
		}
	}
	jumps := map[*Known]string{}
	for n, k := range was.globals {
		is, s := p.Globals[n], now.Defs[n]
		if is == nil || s != nil && s.Atom != nil && is.FP != now.Fingerprint(s.Atom) {
			continue // another file has replaced it since
		}
		globals[n] = k
		if is.jumps {
			jumps[k] = n
		}
	}
	for n, k := range was.locals {
		if is := p.Locals[source][n]; is != nil && is.jumps && is.Addr == k.Addr {
			jumps[k] = n
		}
	}

	state := func(o *obj.File, l map[string]*Known, ran map[string]bool, optimised bool, pl *plain, old []retired) {
		p.Objects[source], p.Locals[source], p.ran[source], p.Optimised[source], p.old = o, l, ran, optimised, old
		if p.plain[source] = pl; pl == nil {
			delete(p.plain, source)
		}
		for n, k := range globals {
			globals[n], p.Globals[n] = p.Globals[n], k
		}
	}
	before, ran, old := p.Locals[source], p.ran[source], p.old
	then := slices.DeleteFunc(slices.Clone(old), func(o retired) bool { return o.plain && o.source == source })
	return &former{
		source: source,
		set:    func() { state(&object, locals, was.ran, true, nil, then) },
		unset:  func() { state(now, before, ran, false, was, old) },
		jumps:  jumps,
	}
}

func (f *former) back(patch *Patch) {
	again := map[uint64]bool{}
	for _, r := range patch.Redirects {
		again[r.At] = true
	}
	for k, n := range f.jumps {
		if again[k.Addr] {
			continue
		}
		again[k.Addr] = true
		if k.jumps {
			patch.Redirects = append(patch.Redirects, Redirect{At: k.Addr, To: k.spans[0].From, Size: k.Size, Body: k.spans[0].From, ToSize: k.spans[0].To - k.spans[0].From, Parts: k.spans[1:], Name: k.spans[0].Name, Source: f.source, Is: k.FP})
		} else {
			patch.Originals = append(patch.Originals, Redirect{At: k.Addr, Size: k.Size, Name: n, Source: f.source, Is: k.FP})
		}
	}
	patch.commit = append([]func(){f.set}, patch.commit...)
}
