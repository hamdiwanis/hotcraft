package session

import (
	"context"
	"errors"
	"sync"

	"github.com/hamdiwanis/hotcraft/internal/child"
)

// A compile in the background has a low priority, and nobody can raise that
// again. If somebody comes to wait for it and other programs leave it hardly any
// processor time, it begins anew, in front.

// rush tells such a compile that somebody waits. A nil one doesn't listen.
type rush struct {
	once sync.Once
	came chan struct{}
}

type rushed struct{}

func withRush(ctx context.Context) (context.Context, *rush) {
	r := &rush{came: make(chan struct{})}
	return context.WithValue(ctx, rushed{}, r), r
}

func rushOf(ctx context.Context) *rush {
	r, _ := ctx.Value(rushed{}).(*rush)
	return r
}

func (r *rush) begin() {
	if r != nil {
		r.once.Do(func() { close(r.came) })
	}
}

func (r *rush) wanted() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.came
}

func isInFront(ctx context.Context) bool { return ctx.Value(inFront{}) != nil }

// promptly does something, and does it again in front if that is needed.
func promptly[T any](ctx context.Context, do func(ctx context.Context) (T, error)) (T, error) {
	out, err := do(ctx)
	if errors.Is(err, child.ErrStarved) && ctx.Err() == nil {
		return do(context.WithValue(ctx, inFront{}, true))
	}
	return out, err
}

// final reports whether a compile would lead to the same error again.
func final(ctx context.Context, err error) bool {
	return ctx.Err() == nil && !errors.Is(err, child.ErrStarved)
}

// turn is for something that only one can do at a time, with the ctx that take
// returns. Whoever waits in front rushes the one before.
type turn struct {
	taken chan struct{}

	mu    sync.Mutex
	by    *rush
	front int // how many wait there
}

var always = func() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

func newTurn() *turn { return &turn{taken: make(chan struct{}, 1)} }

func (t *turn) take(ctx context.Context) (context.Context, error) {
	wanted, waits := rushOf(ctx).wanted(), 0
	if isInFront(ctx) {
		wanted = always
	} else if wanted == nil {
		ctx, _ = withRush(ctx)
	}
	for {
		select {
		case t.taken <- struct{}{}:
			t.mu.Lock()
			defer t.mu.Unlock()
			t.front -= waits
			if t.by = rushOf(ctx); t.front > 0 {
				t.by.begin()
			}
			return ctx, nil
		case <-ctx.Done():
			t.mu.Lock()
			defer t.mu.Unlock()
			t.front -= waits
			return nil, context.Cause(ctx)
		case <-wanted:
			t.mu.Lock()
			wanted, waits = nil, 1
			t.front++
			t.by.begin()
			t.mu.Unlock()
		}
	}
}

func (t *turn) leave() { <-t.taken }
