package link

import (
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// A coroutine that waits has the addresses of its functions in its frame, and its
// variables where they expect them. So those of a changed one aren't redirected:
// all of them get a copy for the coroutines that begin from now on.

// coroutines loads new copies for the changed coroutines of the saved files.
func (l *linker) coroutines() {
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		if old == nil || l.objects[c.Source] == nil {
			continue
		}
		was, is := resumed(old), resumed(c.New)
		changed := map[string]bool{}
		for of, atoms := range is {
			changed[of] = len(was[of]) > 0 && (len(was[of]) != len(atoms) || slices.ContainsFunc(atoms, func(a *obj.Atom) bool { return !l.alike(c, a) }))
		}
		for more := true; more; {
			more = false
			for of, atoms := range is {
				if !changed[of] && len(was[of]) > 0 && slices.ContainsFunc(atoms, func(a *obj.Atom) bool { return resumes(c.New, a, changed) }) {
					changed[of], more = true, true
				}
			}
		}
		for _, of := range slices.Sorted(maps.Keys(changed)) {
			has := slices.ContainsFunc(was[of], func(a *obj.Atom) bool { return l.Program.find(c.Source, a) != nil })
			if !changed[of] || !has || l.pinned(c, of, is[of]) {
				continue
			}
			if !l.canBegin(c.New, of) {
				l.reason("%s changed, and it only runs at startup", obj.Begins(of))
			}
			l.begin(c, of, was[of], is[of])
		}
	}
}

// resumed lists the functions of each coroutine of a file.
func resumed(f *obj.File) map[string][]*obj.Atom {
	out := map[string][]*obj.Atom{}
	for _, a := range f.Atoms {
		if of := coroutine(a); of != "" {
			out[of] = append(out[of], a)
		}
	}
	return out
}

func coroutine(a *obj.Atom) string {
	if a.Kind != obj.Text || obj.IsPart(a.Name()) {
		return ""
	}
	of, _ := obj.Coroutine(a.Name())
	return of
}

// alike reports whether the program has this code already.
func (l *linker) alike(c Change, a *obj.Atom) bool {
	k, fp := l.was(c.Source, a), c.New.Fingerprint(a)
	if k == nil {
		return l.oldFP(c.Source, a.Name()) == fp
	}
	return k.FP == fp && l.current(k, c.Source, c.Source, a)
}

// resumes reports whether code knows the functions of one of these coroutines: an
// optimising compiler may have put that one's frame into its own.
func resumes(f *obj.File, a *obj.Atom, of map[string]bool) bool {
	knows := func(r obj.Reloc) bool { return r.Sym.Atom != nil && of[coroutine(r.Sym.Atom)] }
	seen := []*obj.Atom{a}
	for i := 0; i < len(seen); i++ {
		for _, r := range seen[i].Relocs {
			if knows(r) || slices.ContainsFunc(f.Behind(seen[i], r), knows) {
				return true
			}
			if t := r.Sym.Atom; t != nil && obj.IsPart(t.Name()) && !slices.Contains(seen, t) {
				seen = append(seen, t)
			}
		}
	}
	return false
}

// pinned reports whether a coroutine can't have two versions. In an unoptimised
// file, only the function that begins it shows that it is optimised.
func (l *linker) pinned(c Change, of string, atoms []*obj.Atom) bool {
	if begins := atomOf(c.New, obj.Begins(of)); !l.Optimised[c.Source] && (begins != nil && begins.Fitted || l.Fitted(c.Source, obj.Begins(of))) {
		return true
	}
	return slices.ContainsFunc(atoms, func(a *obj.Atom) bool {
		k := l.was(c.Source, a)
		return k != nil && k.FP == dropped || a.KeepsLabels(l.JumpSize == 4) || c.New.Enters(a) != nil
	})
}

// canBegin reports whether something can still begin a coroutine. Optimised code
// does that without a call.
func (l *linker) canBegin(f *obj.File, of string) bool {
	return slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool {
		return a.Kind == obj.Text && !obj.IsStartup(a.Name()) && !obj.IsPart(a.Name()) && coroutine(a) != of && !l.isSpent(f, a) && resumes(f, a, map[string]bool{of: true})
	})
}

func (l *linker) begin(c Change, of string, was, is []*obj.Atom) {
	name := obj.Begins(of)
	for _, a := range was {
		if k := l.Program.find(c.Source, a); k != nil {
			l.begun = append(l.begun, swap{k, &place{file: l.Objects[c.Source], source: c.Source, atom: a}, c.Source})
			l.patch.Waiting = append(l.patch.Waiting, Redirect{At: k.Addr, Name: a.Name(), Source: c.Source, Size: k.Size})
		}
	}
	for _, a := range is {
		if k := l.was(c.Source, a); k != nil && l.moved[k] == "" {
			l.checkOnce(c.Source, c.New, a)
			l.moved[k] = a.Name()
			l.load(c.New, c.Source, a)
		}
	}
	l.patch.Begun = append(l.patch.Begun, name)
	l.patch.commit = append(l.patch.commit, func() { l.waiting = with(l.waiting, name, true) })
}

// resumed reports whether a function is for a changed coroutine.
func (l *linker) resumed(source string, a *obj.Atom) bool {
	of := coroutine(a)
	return of != "" && slices.ContainsFunc(l.begun, func(c swap) bool { return c.source == source && coroutine(c.pl.atom) == of })
}

// goOn describes the old code of a file's coroutines. One that waits is on no stack.
func (l *linker) goOn(source string) (out []retired) {
	for _, c := range l.begun {
		if c.source == source {
			o := l.retire(c)
			o.spans, o.gone, o.begun = nil, true, true
			out = append(out, o)
		}
	}
	return out
}

// vacate has old code leave before what it relies on changes, which is in function n.
func (l *linker) vacate(o retired, n string) {
	switch {
	case o.begun:
		of, _ := obj.Coroutine(o.name)
		if other, _ := obj.Coroutine(n); other != "" {
			n = obj.Begins(other)
		}
		l.reason("a coroutine that began in the old code of %s may still wait, and that code can't go on with the new %s", obj.Begins(of), n)
	case o.gone:
		l.reason("the program may still call %s, which the new code doesn't have, and which was compiled to fit what changed", o.name)
	default:
		l.patch.Avoid = append(l.patch.Avoid, o.spans...)
	}
}
