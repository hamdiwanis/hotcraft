package session

import (
	"context"
	"maps"
	"os"
	"slices"
	"sync"
	"time"
)

// Group is for programs that run together. What they have in common is compiled
// once for all of them.
type Group struct {
	faster *faster
	pchs   *pchs

	mu   sync.Mutex
	made map[string]*product // by the unit's key
	kept []string            // folders of guests that have left
}

// product is what the compiler made for the first program that needed it. Each
// one reads it for itself: a session changes what it has read.
type product struct {
	turn     chan struct{} // to compile
	mu       sync.RWMutex
	files    map[string]version // what it was made from; nil if they were changing
	object   string
	compiled compiled // only what isn't in the object file
	err      error
}

func NewGroup() *Group { return newGroup(&faster{}, &pchs{}) }

func newGroup(f *faster, p *pchs) *Group {
	return &Group{faster: f, pchs: p, made: map[string]*product{}}
}

// Lead returns the group of a session, for others to join.
func (s *Session) Lead() *Group {
	if s.group.Load() == nil {
		s.group.Store(newGroup(&s.faster, &s.pchs))
	}
	return s.group.Load()
}

func (g *Group) keep(folder string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.kept = append(g.kept, folder)
}

func (g *Group) clean() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, f := range g.kept {
		os.RemoveAll(f)
	}
	g.kept = nil
}

// shared has the project's own precompiled headers, and its modules.
func (s *Session) shared() *pchs {
	if g := s.group.Load(); g != nil {
		return g.pchs
	}
	return &s.pchs
}

// quick has the headers that hcc precompiles to be faster.
func (s *Session) quick() *faster {
	if g := s.group.Load(); g != nil {
		return g.faster
	}
	return &s.faster
}

// compile returns what do made for one of the programs, or does it.
func (g *Group) compile(ctx context.Context, s *Session, u *unit, keep string, do func() (compiled, error)) (compiled, error) {
	if g == nil {
		return do()
	}
	g.mu.Lock()
	p := g.made[u.key]
	if p == nil {
		p = &product{turn: make(chan struct{}, 1)}
		g.made[u.key] = p
	}
	g.mu.Unlock()
	select {
	case p.turn <- struct{}{}:
	case <-ctx.Done():
		return compiled{}, context.Cause(ctx)
	}
	p.mu.RLock()
	if p.current() {
		<-p.turn
		defer p.mu.RUnlock()
		return p.read(s, u, keep)
	}
	p.mu.RUnlock()
	defer func() { <-p.turn }()
	p.clear()
	began, files := time.Now(), u.files()
	before := versions(files)
	c, err := do()
	if err == nil {
		files = append([]string{u.Source}, c.deps...)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if made := unchanged(files, before, began); ctx.Err() == nil && (err != nil || p.store(s, c)) {
		p.files, p.err = made, err
	}
	return c, err
}

func (p *product) current() bool {
	return p.files != nil && (p.err != nil || !missing(p.object)) && maps.Equal(p.files, versions(slices.Collect(maps.Keys(p.files))))
}

func (p *product) store(s *Session, c compiled) bool {
	f, err := os.CreateTemp(s.tmp, "g*.o")
	if err != nil {
		return false
	}
	defer f.Close()
	p.object, p.compiled = f.Name(), compiled{deps: c.deps, all: c.all, by: c.by}
	_, err = f.Write(c.object)
	return err == nil
}

func (p *product) read(s *Session, u *unit, keep string) (compiled, error) {
	if p.err != nil {
		return compiled{}, p.err
	}
	c := p.compiled
	c.deps, c.all = slices.Clone(c.deps), slices.Clone(c.all)
	return s.read(c, p.object, u, c.by, keep)
}

func (p *product) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.object != "" {
		os.Remove(p.object)
	}
	p.files, p.object, p.compiled, p.err = nil, "", compiled{}, nil
}

// Forget deletes what was compiled.
func (g *Group) Forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.made {
		p.clear()
	}
	clear(g.made)
}
