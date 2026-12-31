package main

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/session"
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
		return &making{began: time.Now(), done: make(chan struct{})}, true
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
	if m := t.built; m != nil && last.Before(m.began) && len(r.s.Since(m.began)) == 0 && (m.ended.IsZero() || m.ended.After(asked)) && !m.cut() && len(r.seat.stale) == 0 {
		return m, false
	}
	t.built = &making{began: time.Now(), done: make(chan struct{})}
	return t.built, true
}

// stuck is a program that a build which failed keeps back.
type stuck struct {
	by    *making
	files map[string]string // the other programs' at the end of it
}

// others are the files that only other programs are built from.
func (t *team) others(r *runner) map[string]string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	var out []string
	for _, s := range t.seats {
		if s == r.seat || s.gone {
			continue
		}
		for f := range s.files {
			if !r.seat.files[f] {
				out = append(out, f)
			}
		}
	}
	t.mu.Unlock()
	return stamps(out)
}

// loose reports whether the build that kept a program back may do better now:
// another one did, or a file of another program was saved. What builds write
// themselves doesn't count.
func (r *runner) loose() bool {
	if r.stuck == nil || r.team == nil || r.hold.on && !r.hold.now {
		return false
	}
	t := r.team
	t.mu.Lock()
	last := t.built
	ended, err := last.ended, last.err
	t.mu.Unlock()
	switch {
	case ended.IsZero():
		return false
	case last != r.stuck.by && err == nil:
		return true
	}
	was := r.stuck.files
	saved := diff(was, stamps(slices.Collect(maps.Keys(was))))
	if last == r.stuck.by { // they were read after it, and the clock for their times is a bit behind
		ended = time.Unix(0, 0)
	}
	return len(session.SavedSince(slices.Collect(maps.Keys(saved)), ended)) > 0
}

// overtook returns what a program saved while others had the build run, once.
func (t *team) overtook(r *runner) []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	files := r.seat.stale
	r.seat.stale = nil
	return files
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
		for _, s := range t.seats {
			if s != r.seat {
				s.stale = append(s.stale, session.SavedSince(slices.Collect(maps.Keys(s.files)), m.began)...)
			}
		}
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
