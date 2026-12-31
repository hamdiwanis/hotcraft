package session

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// touches returns the units that may use one of the files.
func (s *Session) touches(files map[string]bool) (out []*unit) {
	gained := s.gaps.gained(files)
	for _, u := range s.units {
		if u.pending || gained[u] || u.uses(files) {
			out = append(out, u)
		}
	}
	return out
}

// uses reports whether a unit is made from one of the files, or what the program
// has of it: a compile without a header that is gone doesn't name it anymore.
func (u *unit) uses(files map[string]bool) bool {
	return slices.ContainsFunc(slices.AppendSeq(u.files(), maps.Keys(u.was.made)), func(f string) bool { return files[f] })
}

// sideBySide compiles units that were saved before the others: as they were, and as
// they are now, which is what it returns. It fails if there is a mistake that
// came with these files, which nothing else changes.
func (s *Session) sideBySide(files map[string]bool, units []*unit, current func() bool) ([]*unit, error) {
	t := s.basis
	if len(units) > s.settings.jobs() {
		return nil, nil // nearly everything is needed anyway
	}
	s.shared().again()
	made, errs := make([]*unit, len(units)), make([]error, len(units))
	sem := make(chan struct{}, max(s.settings.jobs(), 2))
	var wg sync.WaitGroup
	do := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			f()
		}()
	}
	for i, u := range units {
		v := *u
		v.stand, v.past, v.keep = u, nil, s.object(u)
		made[i] = &v
		do(func() { _, errs[i] = s.compileOne(&v) })
		do(func() { s.sooner(t, u) })
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		wg.Wait()
	}()
	s.meanwhile(done)
	if err := context.Cause(s.ctx); err != nil {
		return nil, err
	} else if current != nil && !current() {
		return nil, ErrStale
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var mistakes []error
	for i, u := range units {
		var m *CompileError
		if errors.As(errs[i], &m) && t.errs[u] == nil && !u.lib {
			if u.judge(m); u.uses(files) {
				mistakes = append(mistakes, m)
			}
		}
	}
	return made, join(mistakes)
}

// take gives a unit what was compiled ahead for it, if that still holds.
func (u *unit) take(made []*unit) {
	for _, v := range made {
		if v.stand != u || !v.current() || u.current() || u.last.file == nil {
			continue
		}
		if u.was.file == nil {
			u.was = u.last
		}
		u.last, u.made, u.deps, u.keep, u.mistake = v.last, v.made, v.deps, v.keep, nil
		u.remember(u.last)
	}
}

// sooner compiles a unit as it was, before its turn.
func (s *Session) sooner(t *basis, u *unit) {
	t.mu.Lock()
	j := t.busy[u]
	t.mu.Unlock()
	if j != nil {
		j.stop() // it has the new text
		<-j.done
	}
	t.mu.Lock()
	_, ok := t.found[u]
	if ok = !ok && t.ctx.Err() == nil && slices.Contains(t.units, u); ok {
		t.begin(t.ctx, u)
	}
	t.mu.Unlock()
	if ok {
		s.compileOnce(s.despite(), t, u)
	}
}

// told reports whether no macro names a header of a unit.
func (t *basis) told(u *unit) bool {
	return !slices.ContainsFunc(u.files(), func(f string) bool {
		whole, ok := t.whole[f]
		if !ok {
			_, whole = compdb.Named(t.texts[f])
			t.whole[f] = whole
		}
		return !whole
	})
}

// real returns the unit that this one stands in for.
func (u *unit) real() *unit {
	if u.stand != nil {
		return u.stand
	}
	return u
}
