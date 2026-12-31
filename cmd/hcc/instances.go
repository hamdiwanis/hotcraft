package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// instances are the further ones of a program that a script has started. Each
// has a runner of its own, in a team with the first.
type instances struct {
	next   *runner // is being prepared, or nil
	visit  *session.Visit
	ready  chan error
	cancel context.CancelCauseFunc

	running atomic.Int32
	bye     chan struct{} // closed when they have to go on alone
	all     sync.WaitGroup
}

func (m *instances) count() int {
	if m == nil {
		return 0
	}
	return int(m.running.Load())
}

const mostInstances = 8

// further gets another instance that the script has started.
func (r *runner) further() <-chan *session.Visit {
	if r.first != nil || !r.started || r.more != nil && r.more.next != nil {
		return nil
	}
	return r.s.Further()
}

func (r *runner) prepared() <-chan error {
	if r.more == nil {
		return nil
	}
	return r.more.ready
}

// full says why no other instance can be edited, or nothing.
func (r *runner) full() string {
	switch set := &r.settings; {
	case r.more.count() >= mostInstances:
		return fmt.Sprintf("hcc edits only %d at the same time", mostInstances+1)
	case set.Generate != "" && set.GenerateFrom == nil:
		return fmt.Sprintf(`hcc has to know when to run the generate command for several programs. Name the files that it reads with "generate_from" in %s`, set.Path)
	}
	return ""
}

func (r *runner) invite(v *session.Visit) {
	if why := r.full(); why != "" {
		r.turnAway(v, why)
		return
	}
	if r.more == nil {
		r.more = &instances{bye: make(chan struct{})}
	}
	m := r.more
	m.next = &runner{
		first: r, db: r.db, from: r.from, command: r.command, began: r.began, verbose: r.verbose, exe: r.exe, args: []string{r.exe},
		rec: r.rec, settings: r.settings, base: r.base, informer: r.informer, warned: r.warned, advised: r.advised, told: r.told,
	}
	open, err := r.s.Twin(m.next.choices())
	if err != nil {
		m.next = nil
		r.turnAway(v, fmt.Sprintf("hcc can't edit it: %v", err))
		return
	}
	m.visit, m.ready = v, make(chan error, 1)
	ctx, cancel := context.WithCancelCause(context.Background())
	m.cancel = cancel
	go func() {
		select {
		case <-v.Over():
			cancel(errStopped)
		case <-ctx.Done():
		}
	}()
	go func(next *runner) {
		var err error
		next.s, err = open(ctx)
		m.ready <- err
	}(m.next)
}

func (r *runner) turnAway(v *session.Visit, why string) {
	v.Refuse()
	r.say("!", "pid %d runs %s too, but %s", v.PID(), filepath.Base(r.exe), why)
}

// admit has a runner take over the instance that it was prepared for.
func (r *runner) admit(err error) {
	m := r.more
	o, v := m.next, m.visit
	m.cancel(nil)
	m.next, m.visit = nil, nil
	if err != nil {
		if o.s != nil {
			o.s.Close()
		}
		select {
		case <-v.Over():
		default:
			r.turnAway(v, fmt.Sprintf("hcc can't edit it: %v", err))
		}
		return
	}
	if r.team == nil {
		t := newTeam([]*runner{r})
		t.group = r.s.Lead()
		t.watching(r, r.s.Files())
		r.control.Call(r.name)
		r.s.Agree = t.agree(r)
	}
	o.firstPID = r.s.Conn.PID
	r.team.add(o)
	o.s.Agree, o.s.Inputs = r.team.agree(o), r.settings.Inputs()
	paused := r.hold.on
	m.running.Add(1)
	m.all.Add(1)
	go func() {
		defer m.all.Done()
		defer m.running.Add(-1)
		undo := o.equip()
		defer undo()
		o.closed(o.edit(v, paused))
		r.team.dismiss(o)
		o.close()
	}()
}

// edit returns when the instance has ended, or has to go on alone.
func (r *runner) edit(v *session.Visit, paused bool) error {
	err := r.during(nil, func(ctx context.Context) error { return r.s.Adopt(ctx, v) })
	if err != nil {
		v.Refuse()
		select {
		case <-v.Over():
		case <-r.first.more.bye:
		case <-time.After(200 * time.Millisecond):
			r.say("!", "hcc can't edit it: %v", err)
		}
		return err
	}
	r.started, r.alive, r.behind = true, true, r.s.Behind()
	r.addNew()
	r.watching(0, "watching %s · pid %d", count(len(r.seen), "file"), r.s.Conn.PID)
	r.warn()
	if paused {
		r.pause()
	}
	r.team.here(r)
	return r.attend()
}

// leftAlone is closed when an instance has to go on without hcc.
func (r *runner) leftAlone() <-chan struct{} {
	if r.first == nil {
		return nil
	}
	return r.first.more.bye
}

// letGo leaves the other instances alone when the run is over.
func (r *runner) letGo() {
	m := r.more
	if m == nil {
		return
	}
	if m.next != nil {
		m.cancel(errStopped)
		if <-m.ready; m.next.s != nil {
			m.next.s.Close()
		}
		m.next = nil
	}
	close(m.bye)
	r.team.dismiss(r)
	m.all.Wait()
	r.more = nil
}

// departed ends the run of an instance that has ended. Its exit status is for
// what started it.
func (r *runner) departed(c *session.Crash) error {
	r.hopeless = c
	r.lost()
	if !r.team.stopping(r.first) {
		r.say("·", "the program ended")
	}
	return ended{0}
}

// askFirst passes a restart on: only the first one can start all of them again.
func (r *runner) askFirst() error {
	select {
	case r.first.seat.orders <- errand{cmd: "restart", answer: make(chan outcome, 1), asked: time.Now()}:
	default:
	}
	return nil
}

// restartAll is for another instance that needs it.
func (r *runner) restartAll(o errand) error {
	if !r.tried.Before(o.asked) {
		return nil
	}
	defer r.trying()()
	if !r.accept() {
		return nil
	}
	return r.again(o.asked)
}

// drop lets the other instances end that wait after a crash.
func (r *runner) drop() {
	if r.more.count() == 0 {
		return
	}
	t := r.team
	t.mu.Lock()
	defer t.mu.Unlock()
	r.seat.ending = time.Now()
	for _, s := range t.seats {
		if s.r.first == r && !s.gone {
			select {
			case s.orders <- errand{cmd: "end", answer: make(chan outcome, 1)}:
			default:
			}
		}
	}
}

func (r *runner) dropped() {
	if len(r.crashes) > 0 {
		r.s.Ending()
		r.s.Drop(r.crashes[0])
		r.crashes = nil
	}
}

// add gives a program that came later a name and a seat.
func (t *team) add(r *runner) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seats = slices.DeleteFunc(slices.Clone(t.seats), func(s *seat) bool { return s.gone && s.r.first != nil })
	base := filepath.Base(r.exe)
	name := base
	for n := 2; slices.ContainsFunc(t.seats, func(s *seat) bool { return s.r.name == name }); n++ {
		name = fmt.Sprintf("%s %d", base, n)
	}
	t.seat(r, name)
	r.seat.starting = true
}

// dismiss ends a program's part without a word.
func (t *team) dismiss(r *runner) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r.seat.gone, r.seat.starting = true, false
	t.resign(r.seat)
	for len(r.seat.orders) > 0 {
		close((<-r.seat.orders).answer)
	}
	t.moved.Broadcast()
	t.wake(r.seat)
}

func (t *team) stopping(r *runner) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return r.seat.starting || r.seat.gone || time.Since(r.seat.ending) < patience
}

func (r *runner) errAnother() error {
	return fmt.Errorf("the program is one of several instances. To start all of them again, restart the first one: hcc restart -pid %d", r.firstPID)
}
