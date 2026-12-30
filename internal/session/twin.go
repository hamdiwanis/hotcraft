package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

// Twin gets ready to edit another instance of the program, as it was built. The
// next Patch brings it what was saved since. open does most of the work, and
// may run while this session goes on.
func (s *Session) Twin(settings Settings) (open func(context.Context) (*Session, error), err error) {
	if err := s.learnFor(); err != nil {
		return nil, err
	}
	d := *s.disk
	d.in, d.built = nil, map[string]compiled{}
	n := &Session{guest: true, settings: settings, visit: &Visit{}, disk: &d, foreign: s.foreign, entries: slices.Clone(s.entries), others: slices.Clone(s.others), around: s.around.copy(), untold: slices.Clone(s.untold)}
	n.unread = unread{files: s.unread.files, changes: slices.Clone(s.unread.changes)}
	n.group.Store(s.Lead())
	n.Until(context.Background())

	twins, built := map[*unit]*unit{}, map[*unit]compiled{}
	twin := func(u *unit) *unit {
		if twins[u] == nil {
			t := u.as(*u.usual(), nil)
			t.deps, t.with, t.waiting = slices.Clone(u.deps), nil, false
			twins[u] = t
		}
		return twins[u]
	}
	for _, m := range s.disk.in {
		e := *m
		e.of = twin(m.of)
		d.in = append(d.in, &e)
		if c := s.disk.built[m.Source]; c.file != nil {
			built[e.of] = c
		}
	}
	for _, u := range s.units {
		t := twin(u)
		n.units = append(n.units, t)
		if u.lib && len(u.past) > 0 {
			built[t] = u.past[0]
		}
	}
	kept, fresh := s.keptOf(built), maps.Clone(s.exe.prog.Fresh)
	return func(ctx context.Context) (*Session, error) {
		var err error
		if n.tmp, err = agent.Temporary(); err != nil {
			return nil, err
		}
		if err := n.reopen(ctx, built, kept); err != nil {
			n.Close()
			return nil, err
		}
		for _, m := range d.in {
			if m.of.last.file != nil {
				d.built[m.Source] = m.of.last
			}
		}
		n.exe = n.asBuilt()
		n.exe.prog.Fresh = fresh
		n.unpatch()
		return n, nil
	}, nil
}

// keptOf returns the results that are still there, by unit.
func (s *Session) keptOf(built map[*unit]compiled) map[*unit]*result {
	byKey, out := map[string]*unit{}, map[*unit]*result{}
	for u := range built {
		byKey[u.key] = u
	}
	s.recent.mu.Lock()
	defer s.recent.mu.Unlock()
	for _, a := range s.recent.all {
		if u := byKey[a.u.key]; u != nil && maps.Equal(a.compiled.made, built[u].made) {
			out[u] = a
		}
	}
	return out
}

func (s *Session) reopen(ctx context.Context, built map[*unit]compiled, kept map[*unit]*result) error {
	defer s.Until(ctx)()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	sem := make(chan struct{}, s.settings.jobs())
	for u, was := range built {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, err := s.asItWas(u, was, kept[u])
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, err)
				return
			}
			u.last, u.made, u.deps, u.past = c, c.made, c.deps, []compiled{c}
		}()
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// asItWas returns a result as this session's own.
func (s *Session) asItWas(u *unit, was compiled, a *result) (compiled, error) {
	if s.ctx.Err() != nil {
		return compiled{}, context.Cause(s.ctx)
	}
	if a != nil {
		if c, err := a.open(u); err == nil {
			c.file.Sections = nil
			return c, nil
		}
	}
	current := func() bool {
		return was.made != nil && maps.Equal(was.made, versions(slices.Collect(maps.Keys(was.made))))
	}
	if current() {
		c, err := s.group.Load().compile(s.ctx, s, u, "", func() (compiled, error) { return s.compileWith(s.ctx, u, nil, "", "") })
		if err != nil {
			return c, err
		}
		if c.object, c.made = nil, was.made; current() {
			return c, nil
		}
	}
	return compiled{}, fmt.Errorf("%s was saved since the build, and hcc hasn't kept what the program has of it", filepath.Base(u.Source))
}

func (a *around) copy() around {
	b := *a
	b.files, b.folders, b.inside = maps.Clone(a.files), maps.Clone(a.folders), maps.Clone(a.inside)
	b.unlisted = maps.Clone(a.unlisted)
	b.changed, b.came, b.arrived = maps.Clone(a.changed), maps.Clone(a.came), maps.Clone(a.arrived)
	b.away, b.units, b.standIns, b.hinted, b.sought, b.gone, b.left, b.said = map[string]time.Time{}, map[string]*unit{}, map[string]*unit{}, map[string]bool{}, map[string]time.Time{}, nil, nil, ""
	b.built, b.added, b.dropped, b.options = slices.Clone(a.built), slices.Clone(a.added), slices.Clone(a.dropped), slices.Clone(a.options)
	return b
}
