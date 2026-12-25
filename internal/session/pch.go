package session

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxPCH is how much disk space these may take while nothing uses them.
const maxPCH = 1 << 30

type pchs struct {
	mu    sync.Mutex
	all   map[string]*making
	round int
}

type making struct {
	turn   chan struct{} // to precompile its header
	now    *pch
	err    error
	failed int // the round
}

type pch struct {
	file  string
	clang bool
	deps  []string
	all   []string           // also the system's
	made  map[string]version // the versions of deps, or nil if they were changing
	uses  []used
	size  int64
	used  time.Time
	refs  int
	gone  bool
}

func (q *pchs) again() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.round++
}

func (q *pchs) release(p *pch) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.drop(p)
}

func (q *pchs) drop(p *pch) {
	if p == nil {
		return
	}
	if p.refs--; p.gone && p.refs == 0 {
		q.clean(p)
	}
}

func (q *pchs) clean(p *pch) {
	os.RemoveAll(filepath.Dir(p.file))
	for _, m := range p.uses {
		q.drop(m.pch)
	}
}

// What current returns has to be released.
func (q *pchs) current(ctx context.Context, key string, build func(known []string) (*pch, error)) (*pch, error) {
	q.mu.Lock()
	if q.all == nil {
		q.all = map[string]*making{}
	}
	h := q.all[key]
	if h == nil {
		h = &making{turn: make(chan struct{}, 1)}
		q.all[key] = h
	}
	round := q.round
	q.mu.Unlock()

	select {
	case h.turn <- struct{}{}:
		defer func() { <-h.turn }()
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	old := q.take(h)
	if old != nil && old.made != nil && maps.Equal(old.made, versions(old.deps)) {
		return old, nil
	}
	var known []string
	if old != nil {
		known = old.deps
		defer q.release(old)
	}
	if h.err != nil && h.failed == round {
		return nil, h.err
	}
	p, err := build(known)
	if ctx.Err() == nil {
		h.err, h.failed = err, round
	}
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if old != nil {
		old.gone = true
	}
	p.refs, p.used, h.now = 1, time.Now(), p
	q.room()
	return p, nil
}

func (q *pchs) take(h *making) *pch {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := h.now
	if p == nil || p.gone {
		return nil
	}
	p.refs++
	p.used = time.Now()
	return p
}

func (q *pchs) room() {
	for {
		var total int64
		var oldest *pch
		for _, h := range q.all {
			p := h.now
			if p == nil || p.gone {
				continue
			}
			total += p.size
			if p.refs == 0 && p.size > 0 && (oldest == nil || p.used.Before(oldest.used)) {
				oldest = p
			}
		}
		if total <= maxPCH || oldest == nil {
			return
		}
		oldest.gone = true
		q.clean(oldest)
	}
}

// withHeader adds the project's precompiled header to a command. Without one,
// p is nil. It has to be released.
func (s *Session) withHeader(ctx context.Context, u *unit, args []string) (_ []string, p *pch, err error) {
	if u.PCH != "" {
		if p, err = s.header(ctx, u); err != nil {
			return nil, nil, err
		}
		return u.WithPCH(args, p.file, p.clang), p, nil
	}
	if clang, err := s.isClang(ctx, &u.Entry); !u.Part && err == nil && !clang {
		args = u.After(s.empty(), args)
	}
	return args, nil, nil
}

func (s *Session) header(ctx context.Context, u *unit) (*pch, error) {
	return s.shared().current(ctx, u.SamePCH(), func(known []string) (*pch, error) {
		return s.precompilePCH(ctx, u, append(known, u.PCH))
	})
}

func (s *Session) precompilePCH(ctx context.Context, u *unit, known []string) (p *pch, err error) {
	dir, err := os.MkdirTemp(s.tmp, "h")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	p = &pch{file: filepath.Join(dir, u.HeaderName())}
	if p.clang, err = s.isClang(ctx, &u.Entry); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p.file, []byte(s.first()+include(u.PCH)), 0o600); err != nil {
		return nil, err
	}
	began, before := time.Now(), versions(known)

	deps := filepath.Join(dir, "p.d")
	args, out := u.PrecompilePCH(p.file, deps, p.clang)
	if _, err = s.exec(ctx, u.Dir, args); errors.Is(err, errSlow) {
		return nil, s.tooSlow(u.PCH, u.Dir)
	} else if err != nil {
		return nil, err
	}
	p.deps, p.all = s.deps(deps, &u.Entry)
	p.deps = merge(p.deps, []string{u.PCH})
	p.made = unchanged(p.deps, before, began)
	if fi, err := os.Stat(out); err == nil {
		p.size = fi.Size()
	}
	return p, nil
}

func include(file string) string { return "#include \"" + file + "\"\n" }

// gcc takes the project's .gch, maybe an old one, only for the very first include.
func (s *Session) first() string { return include(s.empty()) }

func (s *Session) empty() string {
	path := filepath.Join(s.tmp, "empty.h")
	if _, err := os.Stat(path); err != nil {
		os.WriteFile(path, nil, 0o600)
	}
	return path
}
