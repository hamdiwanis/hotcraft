package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// maxPCH is how much disk space these may take while nothing uses them.
const maxPCH = 1 << 30

type pchs struct {
	mu    sync.Mutex
	all   map[string]*making
	round int
	same  sync.Map // by sameKey: a module has what a file was compiled to, and what shows its code, or nil
}

type making struct {
	*turn  // to precompile its header
	now    *pch
	err    error
	failed int // the round
}

type pch struct {
	file  string
	clang bool
	deps  []string
	all   []string           // also the system's
	made  map[string]version // the versions of all, or nil if they were changing
	found [sha256.Size]byte  // of the places for headers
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

// current returns the latest one, if found still says the same of its files. It
// has to be released.
func (q *pchs) current(ctx context.Context, key string, found func([]string) [sha256.Size]byte, build func(ctx context.Context, known []string) (*pch, error)) (*pch, error) {
	q.mu.Lock()
	if q.all == nil {
		q.all = map[string]*making{}
	}
	h := q.all[key]
	if h == nil {
		h = &making{turn: newTurn()}
		q.all[key] = h
	}
	round := q.round
	q.mu.Unlock()

	ctx, err := h.take(ctx)
	if err != nil {
		return nil, err
	}
	defer h.leave()
	old := q.take(h)
	if old != nil && old.made != nil && !missing(old.file) && maps.Equal(old.made, versions(old.all)) && found(old.all) == old.found {
		return old, nil
	}
	var known []string
	if old != nil {
		known = old.all
		defer q.release(old)
	}
	if h.err != nil && h.failed == round {
		return nil, h.err
	}
	p, err := promptly(ctx, func(ctx context.Context) (*pch, error) { return build(ctx, known) })
	if final(ctx, err) {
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
	return s.shared().current(ctx, u.SamePCH(), s.finds(&u.Entry), func(ctx context.Context, known []string) (*pch, error) {
		return s.precompilePCH(ctx, u, append(known, u.PCH))
	})
}

func (s *Session) finds(e *compdb.Entry) func([]string) [sha256.Size]byte {
	return func(files []string) [sha256.Size]byte {
		sum, _ := s.found(e, files, time.Now())
		return sum
	}
}

// date notes what a compile that began then was made from.
func (s *Session) date(p *pch, e *compdb.Entry, before map[string]version, began time.Time) {
	var ok bool
	if p.found, ok = s.found(e, p.all, began); ok {
		p.made = unchanged(p.all, before, began)
	}
}

func (s *Session) precompilePCH(ctx context.Context, u *unit, known []string) (p *pch, err error) {
	_, err = s.within("h", func(dir string) (err error) {
		p, err = s.precompilePCHIn(ctx, dir, u, known)
		return err
	})
	return p, err
}

func (s *Session) precompilePCHIn(ctx context.Context, dir string, u *unit, known []string) (p *pch, err error) {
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
	if err = s.compiler(ctx, &u.Entry, args); errors.Is(err, errSlow) {
		return nil, s.tooSlow(u.PCH, u.Dir)
	} else if err != nil {
		return nil, err
	}
	if p.deps, p.all, err = s.deps(deps, &u.Entry); err != nil {
		return nil, err
	}
	p.deps, p.all = merge(p.deps, []string{u.PCH}), merge(p.all, []string{u.PCH})
	s.date(p, &u.Entry, before, began)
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
