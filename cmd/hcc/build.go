package main

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// making is a run of the build command. The programs of a team share it.
type making struct {
	began, ended time.Time
	done         chan struct{}
	out          string
	err          error
}

// share returns the build that a program needs: one that began after since and
// after the last change of its files, and that hadn't ended before it was asked
// for. If it is a new one, the caller has to run it.
func (t *team) share(r *runner, asked, since time.Time) (m *making, mine bool) {
	if t == nil {
		return &making{done: make(chan struct{})}, true
	}
	last := since
	const coarse = 20 * time.Millisecond // file times are behind by up to that
	for _, f := range r.s.Files() {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().Add(coarse).After(last) {
			last = fi.ModTime().Add(coarse)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.built; m != nil && last.Before(m.began) && len(r.s.Since(m.began)) == 0 && (m.ended.IsZero() || m.ended.After(asked)) && !m.cut() {
		return m, false
	}
	t.built = &making{began: time.Now(), done: make(chan struct{})}
	return t.built, true
}

func (m *making) cut() bool { return errors.As(m.err, &ended{}) || errors.Is(m.err, errStopped) }

// errAbandoned means that the program ended that the build was run for.
var errAbandoned = errors.New("the build was stopped")

// run runs the build, or waits for the program that does.
func (m *making) run(r *runner, mine bool) (string, error) {
	if !mine {
		r.unlock() // the other one waits for that
		if err := r.until(m.done, false, func() {}); err != nil {
			return "", err
		}
		if m.cut() {
			return "", errAbandoned
		}
		if err := r.lock(syscall.LOCK_SH, false); err != nil {
			return "", err
		}
		return m.out, m.err
	}
	out, err := r.build(false)
	if t := r.team; t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
	}
	m.out, m.err, m.ended = out, err, time.Now()
	close(m.done)
	return out, err
}

// lock waits for a turn to build, or only to read what was built, with LOCK_EX
// or LOCK_SH. Two builds at the same time would spoil each other's files, also
// if they belong to two hcc's.
func (r *runner) lock(how int, live bool) error {
	r.unlock()
	f := r.buildFolder()
	try := func() bool {
		return f == nil || syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) != syscall.EWOULDBLOCK
	}
	if !try() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			for t0, told := time.Now(), false; ctx.Err() == nil && !try(); time.Sleep(20 * time.Millisecond) {
				if !told && time.Since(t0) > time.Second {
					told = true
					r.say("·", "another build uses %s, waiting for it", f.Name())
				}
			}
		}()
		if err := r.until(done, live, cancel); err != nil {
			<-done
			f.Close()
			return err
		}
	}
	r.locked = f
	return nil
}

// buildFolder opens the folder that stands for the build, or returns nil if
// the build has yet to make it.
func (r *runner) buildFolder() *os.File {
	dir := folder(cmp.Or(r.from, r.folder()))
	if p, err := filepath.EvalSymlinks(filepath.Join(dir, "compile_commands.json")); err == nil {
		dir = filepath.Dir(p)
	}
	f, _ := os.Open(dir)
	return f
}

// reading lets others read the build too, but not start one.
func (r *runner) reading() {
	if r.locked != nil {
		syscall.Flock(int(r.locked.Fd()), syscall.LOCK_SH)
	}
}

func (r *runner) unlock() {
	if r.locked != nil {
		r.locked.Close()
		r.locked = nil
	}
}
