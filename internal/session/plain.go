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

// source finds the file that a user means: a path, or the end of one.
func (s *Session) source(name string) (*unit, error) {
	fi, _ := os.Stat(name)
	var found []*unit
	for _, u := range s.units {
		if is, err := os.Stat(u.Source); fi != nil && err == nil && os.SameFile(fi, is) {
			found = []*unit{u}
			break
		}
		if strings.HasSuffix(u.Source, "/"+filepath.Clean(name)) {
			found = append(found, u)
		}
	}
	switch {
	case len(found) == 0:
		return nil, fmt.Errorf("the program has no source file %s", name)
	case len(found) > 1:
		return nil, fmt.Errorf("several files are called %s, such as %s and %s; give more of the path", name, found[0].Source, found[1].Source)
	}
	return found[0], nil
}

// Deoptimized lists the sources that run without optimisation for now.
func (s *Session) Deoptimized() []string {
	var out []string
	for _, u := range s.units {
		if u.optimised != nil {
			out = append(out, u.Source)
		}
	}
	return out
}

// whole fails if the program doesn't have the unit's source as it is now.
func (s *Session) whole(u *unit) error {
	is := s.prog.Objects[u.Source]
	if u.current() && u.last.file == is {
		return nil
	}
	if _, err := s.compileOne(u); err != nil {
		return err
	}
	if pairs, why := obj.Same(is, u.last.file); why != "" || len(pairs) > 0 {
		return fmt.Errorf("%s has changes that aren't in the program", filepath.Base(u.Source))
	}
	return nil
}

// Deoptimize gives a source file of the running program unoptimised code, which
// a debugger can follow. Saves of it stay unoptimised until Optimize.
func (s *Session) Deoptimize(name string) (*Result, error) {
	u, err := s.source(name)
	switch {
	case err != nil:
		return nil, err
	case u.optimised != nil:
		return nil, fmt.Errorf("%s runs without optimisation already", filepath.Base(u.Source))
	case u.Optimised() == "":
		return nil, fmt.Errorf("%s isn't optimised", filepath.Base(u.Source))
	case s.prog.Unsure[u.Source] != nil:
		return nil, errors.New(s.prog.Unsure[u.Source].Why)
	}
	if err := s.whole(u); err != nil {
		return nil, err
	}
	was := u.Entry
	relies, err := s.relies(u)
	if err != nil {
		return nil, err
	}
	return s.switchTo(u, was.Unoptimised(), &was, func(c compiled) (*link.Patch, error) {
		return s.prog.Deoptimize(u.Source, c.file, relies)
	})
}

// Optimize puts it back, with the changes made meanwhile.
func (s *Session) Optimize(name string) (*Result, error) {
	u, err := s.source(name)
	switch {
	case err != nil:
		return nil, err
	case u.optimised == nil:
		return nil, fmt.Errorf("%s has its usual optimisation", filepath.Base(u.Source))
	}
	if err := s.whole(u); err != nil {
		return nil, err
	}
	return s.switchTo(u, *u.optimised, nil, func(c compiled) (*link.Patch, error) {
		return s.prog.Optimize(u.Source, c.file)
	})
}

// as is the same file, compiled by another command. The one that makes
// precompiled headers may be busy with the unit itself.
func (u *unit) as(e compdb.Entry, optimised *compdb.Entry) *unit {
	return &unit{Entry: e, optimised: optimised, deps: u.deps, with: u.with, first: u.first, objects: u.objects, used: u.used, lost: u.lost, edited: u.edited}
}

func (s *Session) exchange(u, v *unit) {
	s.units[slices.Index(s.units, u)] = v
	for _, w := range s.units {
		if i := slices.Index(w.with, u); i >= 0 {
			w.with = slices.Clone(w.with)
			w.with[i] = v
		}
	}
	s.drop(u)
	if u.keep != "" {
		os.Remove(u.keep)
	}
}

// switchTo compiles a unit in another way and patches the program with it.
func (s *Session) switchTo(u *unit, e compdb.Entry, optimised *compdb.Entry, patch func(compiled) (*link.Patch, error)) (res *Result, err error) {
	t0 := time.Now()
	v := u.as(e, optimised)
	v.keep = filepath.Join(s.tmp, fmt.Sprintf("debug-%p.o", v))
	defer func() {
		if err != nil {
			os.Remove(v.keep)
		}
	}()
	c, err := s.compileOne(v)
	if err != nil {
		return nil, err
	}
	if !v.current() || !u.current() {
		return nil, ErrStale
	}
	res = &Result{Compile: time.Since(t0), Sources: 1}
	t0 = time.Now()
	p, err := patch(c)
	if err != nil {
		var re *link.Restart
		if errors.As(err, &re) {
			re.Reasons = demangle(re.Reasons)
		}
		return nil, err
	}
	res.Link = time.Since(t0)
	defer s.release()
	if err := s.change(p, res, carry{}); err != nil {
		return nil, err
	}
	v.types = c.types
	s.exchange(u, v)
	if v.edited {
		s.speedUp(v)
	}
	res.Stay = demangle(p.Stay)
	return res, nil
}

// relies finds out which functions of an optimised unit are fitted to the
// registers that the ones they call leave alone, or to how those use the stack.
// gcc does that. Without it, the others come out the same.
func (s *Session) relies(u *unit) (func(string) bool, error) {
	if clang, err := isClang(context.Background(), u); err != nil || clang {
		return func(string) bool { return false }, err
	}
	v := &unit{Entry: u.Entry}
	v.Args = append(slices.Clone(v.Args), "-fno-ipa-ra", "-fno-ipa-stack-alignment")
	c, err := s.compileWith(context.Background(), v, nil, "", "")
	if err != nil { // an older gcc
		return func(string) bool { return true }, nil
	}
	return func(n string) bool {
		a, b := u.last.file.Defs[n], c.file.Defs[n]
		return a == nil || a.Atom == nil || b == nil || b.Atom == nil || u.last.file.Fingerprint(a.Atom) != c.file.Fingerprint(b.Atom)
	}, nil
}
