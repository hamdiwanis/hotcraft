package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// source finds the file that a user means: a path, or the end of one. The
// program and its libraries may compile it in different ways.
func (s *Session) source(name string) ([]*unit, error) {
	fi, _ := os.Stat(name)
	var found []string
	for _, u := range s.units {
		if is, err := os.Stat(u.Source); fi != nil && err == nil && os.SameFile(fi, is) {
			found = []string{u.Source}
			break
		}
		if strings.HasSuffix(u.Source, "/"+filepath.Clean(name)) && !slices.Contains(found, u.Source) {
			found = append(found, u.Source)
		}
	}
	switch {
	case len(found) == 0:
		return nil, fmt.Errorf("the program has no source file %s", name)
	case len(found) > 1:
		return nil, fmt.Errorf("several files are called %s, such as %s and %s; give more of the path", name, found[0], found[1])
	}
	return slices.DeleteFunc(slices.Clone(s.units), func(u *unit) bool { return u.Source != found[0] }), nil
}

// Deoptimized lists the sources that run without optimisation for now.
func (s *Session) Deoptimized() []string {
	var out []string
	for _, u := range s.units {
		if u.optimised != nil && !slices.Contains(out, u.Source) {
			out = append(out, u.Source)
		}
	}
	return out
}

// asBefore fails if a module doesn't have the part's source as it is now.
func (s *Session) asBefore(p *part) error {
	u, is := p.unit, p.in.prog.Objects[p.unit.Source]
	if u.current() && u.last.file == is.Compiled() {
		return nil
	}
	if _, err := s.compileOne(u); err != nil {
		return err
	}
	if pairs, why := obj.Same(is.Compiled(), u.last.file); why != "" || len(pairs) > 0 {
		return fmt.Errorf("%s has changes that aren't in the program", filepath.Base(u.Source))
	}
	u.was = compiled{}
	return nil
}

// Deoptimize gives a source file of the running program unoptimised code, which
// a debugger can follow. Saves of it stay unoptimised until Optimize.
func (s *Session) Deoptimize(ctx context.Context, name string) (*Result, error) {
	defer s.Until(ctx)()
	if err := s.learnFor(); err != nil {
		return nil, err
	}
	units, err := s.source(name)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(units[0].Source)
	if slices.ContainsFunc(units, func(u *unit) bool { return u.optimised != nil }) {
		return nil, fmt.Errorf("%s runs without optimisation already", base)
	}
	if units = slices.DeleteFunc(units, func(u *unit) bool { return u.Optimised() == "" }); len(units) == 0 {
		return nil, fmt.Errorf("%s isn't optimised", base)
	}
	to, relies := map[*unit]*unit{}, map[*unit]func(string) bool{}
	for _, u := range units {
		was := u.Entry
		to[u] = u.as(was.Unoptimised(), &was)
		if relies[u], err = s.relies(u); err != nil {
			return nil, err
		}
	}
	return s.switchTo(to, relies, link.Deoptimize)
}

// Optimize puts it back, with the changes made meanwhile.
func (s *Session) Optimize(ctx context.Context, name string) (*Result, error) {
	defer s.Until(ctx)()
	if err := s.learnFor(); err != nil {
		return nil, err
	}
	units, err := s.source(name)
	if err != nil {
		return nil, err
	}
	to := map[*unit]*unit{}
	for _, u := range units {
		if u.optimised != nil {
			to[u] = u.as(*u.optimised, nil)
		}
	}
	if len(to) == 0 {
		return nil, fmt.Errorf("%s has its usual optimisation", filepath.Base(units[0].Source))
	}
	return s.switchTo(to, nil, link.Optimize)
}

// as is the same file, compiled by another command. The one that makes
// precompiled headers may be busy with the unit itself.
func (u *unit) as(e compdb.Entry, optimised *compdb.Entry) *unit {
	return &unit{Entry: e, key: e.Key(), since: u.since, from: u.from, optimised: optimised, deps: u.deps, with: u.with, objects: u.objects, built: u.built, used: u.used, lost: u.lost, edited: u.edited, lib: u.lib, like: u.like, news: u.news, waiting: u.waiting}
}

// usual is the command that the project builds it with.
func (u *unit) usual() *compdb.Entry {
	if u.optimised != nil {
		return u.optimised
	}
	return &u.Entry
}

func (s *Session) exchange(u, v *unit) {
	s.units[slices.Index(s.units, u)] = v
	for _, w := range s.units {
		if i := slices.Index(w.with, u); i >= 0 {
			w.with = slices.Clone(w.with)
			w.with[i] = v
		}
	}
	for _, m := range s.modules() {
		if p := m.parts[u.Source]; p != nil && p.unit == u {
			p.unit = v
		}
	}
	for _, m := range s.disk.in {
		if m.of == u {
			m.of = v
		}
	}
	s.drop(u)
	if u.keep != "" {
		os.Remove(u.keep)
	}
}

// switchTo compiles units in another way and patches all modules that have them.
func (s *Session) switchTo(to map[*unit]*unit, relies map[*unit]func(string) bool, prepare func([]link.Part) ([]*link.Patch, error)) (res *Result, err error) {
	var switched []*part
	for _, v := range to {
		v.keep = s.object(v)
		defer func() {
			if !slices.Contains(s.units, v) {
				os.Remove(v.keep)
			}
		}()
	}
	defer s.release()
	err = s.steady(func() error {
		if err := s.started(); err != nil {
			return err
		}
		t0 := time.Now()
		switched, res = nil, &Result{}
		mods := s.modules()
		parts := make([]link.Part, len(mods))
		for i, m := range mods {
			parts[i].Program = m.prog
			for src, p := range m.parts {
				u := p.unit
				v := to[u]
				if v == nil || v.optimised == nil && m.prog.Unsure[src] != nil {
					continue // the library was loaded later, so it's optimised
				} else if why := m.prog.Unsure[src]; why != nil {
					return errors.New(why.Why)
				} else if err := s.asBefore(p); err != nil {
					return err
				} else if !v.current() {
					if _, err := s.compileOne(v); err != nil {
						return err
					}
					res.Sources++
				}
				if !v.current() || !u.current() {
					return ErrStale
				}
				is := v.last
				if is.file, err = m.prog.Call(src, is.file, nil); err != nil {
					return &link.Restart{Reasons: []string{err.Error()}}
				} else if is.file != v.last.file {
					is.types = renamed(is.types, is.file)
				}
				parts[i].Changes = append(parts[i].Changes, link.Change{Source: src, New: is.file, Relies: relies[u]})
				p.next, switched = is, append(switched, p)
			}
		}
		if len(switched) == 0 && relies != nil {
			for u := range to {
				if !u.lib {
					return fmt.Errorf("nothing in the program uses %s", filepath.Base(u.Source))
				}
			}
			return errors.New("the program hasn't loaded the library that has this file")
		}
		res.Compile = time.Since(t0)
		t0 = time.Now()
		patches, err := prepare(parts)
		if err != nil {
			return readable(err)
		}
		res.Link = time.Since(t0)
		units := map[*part]*unit{}
		for _, p := range switched {
			units[p] = to[p.unit]
		}
		if err := s.change(mods, patches, units, res, carry{}, true, func() {}); err != nil {
			return err
		}
		for u, v := range to {
			if v.optimised == nil || slices.ContainsFunc(switched, func(p *part) bool { return p.unit == u }) {
				s.exchange(u, v)
			}
		}
		for _, p := range switched {
			p.types, p.debug = p.next.types, p.next.debug
		}
		for _, p := range patches {
			res.Stay = append(res.Stay, p.Stay...)
		}
		slices.Sort(res.Stay)
		res.Stay = demangle(slices.Compact(res.Stay))
		return s.follow(mods, patches, res, false)
	})
	if err != nil {
		return nil, err
	}
	for _, v := range to {
		if v.edited && slices.Contains(s.units, v) {
			s.speedUp(v)
		}
	}
	return res, nil
}

// relies finds out which functions of an optimised unit are fitted to the
// registers that the ones they call leave alone, or to how those use the stack.
// gcc does that. Without it, the others come out the same.
func (s *Session) relies(u *unit) (func(string) bool, error) {
	if clang, err := s.isClang(s.ctx, &u.Entry); err != nil || clang {
		return func(string) bool { return false }, err
	}
	v := &unit{Entry: u.Entry}
	v.Args = append(slices.Clone(v.Args), "-fno-ipa-ra", "-fno-ipa-stack-alignment")
	c, err := s.compileWith(s.ctx, v, nil, "", "")
	if err != nil { // an older gcc
		return func(string) bool { return true }, nil
	}
	return func(n string) bool {
		a, b := u.last.file.Defs[n], c.file.Defs[n]
		return a == nil || a.Atom == nil || b == nil || b.Atom == nil || u.last.file.Fingerprint(a.Atom) != c.file.Fingerprint(b.Atom)
	}, nil
}
