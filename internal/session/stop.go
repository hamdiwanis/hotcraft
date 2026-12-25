package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// inFront marks the compiles that somebody waits for.
type inFront struct{}

// Until has the compiles that somebody waits for end with ctx, until undo.
func (s *Session) Until(ctx context.Context) (undo func()) {
	was := s.ctx
	s.ctx = context.WithValue(ctx, inFront{}, true)
	return func() { s.ctx = was }
}

type whole struct{}

// Newer returns a ctx that also ends with ErrStale, when a newer save comes.
// That doesn't matter anymore once the program is being changed.
func Newer(ctx context.Context) (save context.Context, newer func()) {
	save, end := context.WithCancelCause(context.WithValue(ctx, whole{}, ctx))
	return save, func() { end(ErrStale) }
}

// lastStop is called before the program is changed.
func (s *Session) lastStop() error {
	if err := context.Cause(s.ctx); err != nil {
		return err
	}
	s.ctx = s.despite()
	return nil
}

// despite returns the ctx of what a newer save needs too.
func (s *Session) despite() context.Context {
	if ctx, ok := s.ctx.Value(whole{}).(context.Context); ok {
		return context.WithValue(ctx, inFront{}, true)
	}
	return s.ctx
}

// cut reports whether err means that nothing was done, as there is a newer
// save or something else to handle first.
func (s *Session) cut(err error) bool {
	why := context.Cause(s.ctx)
	return errors.Is(err, ErrStale) || why != nil && errors.Is(err, why)
}

var errSlow = errors.New("the compiler took too long")

func (s *Session) tooSlow(file, dir string) error {
	return &CompileError{Output: fmt.Sprintf("%s: the compiler wasn't done after %s, so hcc stopped it. compile_limit in hotcraft.json sets how long it may take", filepath.Base(file), inWords(s.settings.CompileLimit)), Dir: dir, Slow: true}
}

func hung(err error) bool {
	var ce *CompileError
	return errors.As(err, &ce) && ce.Slow
}

func inWords(d time.Duration) string {
	n, unit := d.Seconds(), "second"
	if d >= time.Minute && d%time.Minute == 0 {
		n, unit = d.Minutes(), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%g %s", n, unit)
}
