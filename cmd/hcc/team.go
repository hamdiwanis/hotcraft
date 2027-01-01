package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// team are programs that run side by side, each with a runner of its own. A
// save goes to all that contain the file or to none of them: two programs that
// talk to each other would misunderstand each other if only one had the change.
// A nil team is one program alone.
type team struct {
	group *session.Group
	seats []*seat

	mu    sync.Mutex
	moved *sync.Cond
	save  *save   // the one that is being handled
	built *making // the last build

	signalled time.Time // when all programs were last asked to end

	generating sync.Mutex
	generated  map[string]string // the files that the last generate command read
}

// seat is what the team knows about a program.
type seat struct {
	r     *runner
	gone  bool
	files map[string]bool
	stale []string // files saved while another program had the build run, so object files may be older

	looked time.Time         // when it last had nothing to do
	ready  time.Time         // since when it has a save to handle, or 0
	now    map[string]string // the files then
	fresh  bool              // it is a new save, not one that had to wait

	waits    bool      // for others that couldn't take a change that it can take
	blocks   bool      // others may have to wait for it
	starting bool      // it is about to start again
	ending   time.Time // when it was told to end

	told outcome // what the last save together led to

	soon   chan struct{} // gets a value when there is something to do
	orders chan errand
}

// errand is what a program was asked, for the others to do as well.
type errand struct {
	cmd    string
	answer chan outcome // closed if there is none
	asked  time.Time
}

// save is a save that some of the programs take part in.
type save struct {
	parts []*part
	over  chan struct{} // closed when it is
}

type part struct {
	*seat
	started, passed, finished bool
	arrived                   int      // at the gate
	out                       *attempt // nil if there is nothing to tell
}

// attempt is what a save led to in one program.
type attempt struct {
	res          *session.Result
	err          error
	repeated     bool // the error was reported before
	follows      bool // the first instance starts all of them again
	changed      map[string]bool
	waited, took time.Duration
}

// heldBack is why a program that could take a save doesn't get it.
type heldBack struct{ by []string }

func (h *heldBack) Error() string {
	has := "has"
	if len(h.by) > 1 {
		has = "have"
	}
	return fmt.Sprintf("the old code stays until %s %s the change too", and(h.by), has)
}

func and(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// newTeam gives each program a name. They start in this order.
func newTeam(runners []*runner) *team {
	t := &team{group: session.NewGroup()}
	t.moved = sync.NewCond(&t.mu)
	count := map[string]int{}
	for _, r := range runners {
		name := filepath.Base(cmp.Or(r.exe, r.args[0]))
		if count[name]++; count[name] > 1 {
			name = fmt.Sprintf("%s %d", name, count[name])
		}
		t.seat(r, name)
	}
	return t
}

func (t *team) seat(r *runner, name string) {
	r.team, r.name, r.seat = t, name, &seat{r: r, soon: make(chan struct{}, 1), orders: make(chan errand, 16)}
	t.seats = append(t.seats, r.seat)
}

func (t *team) agree(r *runner) func(context.Context, bool) error {
	return func(ctx context.Context, last bool) error { return t.gate(ctx, r, last) }
}

// write is for what concerns all programs.
func (t *team) write(r *runner, mark, text string) {
	if t == nil || t.leads(r) {
		write(mark, text)
	}
}

func (t *team) leads(r *runner) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := slices.IndexFunc(t.seats, func(s *seat) bool { return !s.gone })
	return i >= 0 && t.seats[i] == r.seat
}

func (t *team) prepare(ctx context.Context, r *runner) (*session.Session, error) {
	if t == nil {
		return session.Prepare(ctx, r.db, r.exe, r.choices())
	}
	s, err := t.group.Prepare(ctx, r.db, r.exe, r.choices())
	if err == nil {
		s.Agree = t.agree(r)
		s.NoInput = r.seat != t.seats[0]
	}
	return s, err
}

// run returns when all programs have ended, with the first exit status that
// isn't 0.
func (t *team) run() (code int, err error) {
	var all []*runner
	for _, s := range t.seats {
		all = append(all, s.r)
	}
	defer all[0].informer.start()()
	defer func() {
		for _, r := range all {
			r.close()
		}
	}()
	for _, r := range all {
		r.informer = all[0].informer
		err = cmp.Or(err, r.open())
	}
	if err == nil && all[0].settings.Generate != "" && all[0].settings.GenerateFrom == nil {
		err = fmt.Errorf(`with -and, hcc has to know when to run the generate command. Name the files that it reads with "generate_from" in %s`, all[0].settings.Path)
	}
	if err == nil {
		err = ready(all...)
	}
	if err != nil {
		for _, r := range all {
			code, err = r.closed(err)
		}
		return code, err
	}
	t.group.Forget()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		for range sig {
			t.mu.Lock()
			t.signalled = time.Now()
			t.mu.Unlock()
		}
	}()
	left := func(s *seat, err error) {
		c, err := s.r.closed(err)
		if err != nil {
			c = 1
			s.r.say("✗", "%v", err)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if code == 0 {
			code = c
		}
		t.leave(s, c)
		t.mu.Unlock()
		s.r.letGo()
		t.mu.Lock()
	}
	var wg sync.WaitGroup
	for _, s := range t.seats {
		if err := s.r.begin(); err != nil {
			left(s, err)
		}
	}
	for _, s := range t.seats {
		s.r.unlock()
		if !s.gone {
			wg.Add(1)
			go func() {
				defer wg.Done()
				left(s, s.r.attend())
			}()
		}
	}
	wg.Wait()
	return code, nil
}

// leave is for a program that ended. The lock is held.
func (t *team) leave(s *seat, code int) {
	s.gone, s.starting = true, false
	t.resign(s)
	for len(s.orders) > 0 {
		close((<-s.orders).answer)
	}
	var rest []string
	for _, o := range t.seats {
		if !o.gone && o.r.first != s.r {
			rest = append(rest, o.r.name)
		}
	}
	if len(rest) > 0 && time.Since(t.signalled) > patience {
		goes := "goes"
		if len(rest) > 1 {
			goes = "go"
		}
		s.r.say("·", "ended with status %d; %s %s on", code, and(rest), goes)
	}
	t.moved.Broadcast()
}

// resign takes a program out of the current save. The lock is held.
func (t *team) resign(s *seat) {
	s.ready = time.Time{}
	if p := t.save.part(s); p != nil && !p.finished {
		p.finished = true
		t.finished()
	}
}

// retire takes a program that was told to end out of the current save.
func (t *team) retire(r *runner) {
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.resign(r.seat)
	}
}

func (v *save) part(s *seat) *part {
	if v != nil {
		for _, p := range v.parts {
			if p.seat == s {
				return p
			}
		}
	}
	return nil
}

// away says that a program can't take part in saves for a while. Changes wait
// for it.
func (t *team) away(r *runner) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resign(r.seat)
	r.seat.starting = true
}

// current says that a program has started with all changes. A library that it
// loads later gets its own then.
func (t *team) current(r *runner) {
	r.behind = false
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		r.seat.waits, r.seat.blocks = false, false
	}
}

// back says that it can again, unless a script has yet to start it.
func (t *team) back(r *runner) {
	if !r.started || r.came == nil {
		t.here(r)
	}
}

func (t *team) here(r *runner) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r.seat.starting = false
	behind := r.s.Behind()
	r.seat.blocks = r.seat.blocks && behind
	r.seat.waits = (r.seat.waits || r.behind) && !r.seat.blocks && behind // for its patches, after a restart
	t.moved.Broadcast()
	t.wake(r.seat)
}

// wake has the other programs look for something to do. The lock is held.
func (t *team) wake(but *seat) {
	for _, s := range t.seats {
		if s != but {
			select {
			case s.soon <- struct{}{}:
			default:
			}
		}
	}
}

func (t *team) nudge(r *runner) {
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.wake(r.seat)
	}
}

func (t *team) nudges(r *runner) <-chan struct{} {
	if t == nil {
		return nil
	}
	return r.seat.soon
}

func (t *team) orders(r *runner) <-chan errand {
	if t == nil {
		return nil
	}
	return r.seat.orders
}

// pass has the other programs do what one was asked to.
func (t *team) pass(r *runner, cmd string) (answers []chan outcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.seats {
		if s != r.seat && !s.gone {
			o := errand{cmd: cmd, answer: make(chan outcome, 1)}
			s.orders <- o
			answers = append(answers, o.answer)
		}
	}
	return answers
}

// together carries out a request that is for all programs.
func (r *runner) together(cmd string) (any, error) {
	if r.team == nil {
		return r.saves(cmd)
	}
	began := control.Event{}.Stamp().Time
	answers := r.team.pass(r, cmd)
	v, err := r.saves(cmd)
	if err != nil {
		return v, err
	}
	last := r.result.Time
	var others []outcome
	for !r.signalled() && (len(answers) > 0 || r.team.waits()) {
		select {
		case o := <-r.seat.orders:
			err = r.serve(o)
		case o, ok := <-cmp.Or(append(answers, nil)...):
			if answers = answers[1:]; ok {
				others = append(others, o)
			}
		case c := <-r.control.Asks():
			c.Answer(r.status(c.Request, r.facts()))
		case <-time.After(10 * time.Millisecond):
			err = r.look()
		}
		if err != nil {
			return nil, fatal{err}
		}
	}
	if cmd != "patch" {
		return v, nil
	}
	out, ok := v.(outcome)
	if e, is := v.(control.Event); is {
		e.Program = r.name
		out = outcome{Event: e}
	} else if !ok {
		return v, nil
	}
	if r.result.Time != last {
		out = r.result
	}
	r.team.renew(others, began)
	out.Others = others
	return out, nil
}

// renew is for programs that took part in the save, but not when they were asked:
// another one that was ready can have brought them in before, or after they answered.
func (t *team) renew(answers []outcome, began string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, a := range answers {
		for _, s := range t.seats {
			if s.r.name == a.Program && s.told.Time > began && (s.told.Time > a.Time || a.Event.Event == "unchanged") {
				answers[i] = s.told
			}
		}
	}
}

// serve carries out what another program was asked.
func (r *runner) serve(o errand) error {
	defer close(o.answer)
	switch {
	case o.cmd == "end":
		r.dropped()
		return nil
	case r.ordered:
		return nil
	case o.cmd == "restart" && o.asked != (time.Time{}):
		return r.restartAll(o)
	}
	v, err := r.saves(o.cmd)
	switch v := v.(type) {
	case outcome:
		o.answer <- v
	case control.Event:
		v.Program = r.name
		o.answer <- outcome{Event: v}
	}
	var f fatal
	if errors.As(err, &f) {
		return f.error
	}
	return nil
}

// generate runs the generate command, unless it ran already for these files.
func (t *team) generate(files map[string]string, run func() (string, error)) (string, error) {
	if t == nil {
		return run()
	}
	t.generating.Lock()
	defer t.generating.Unlock()
	if t.generated != nil && maps.Equal(t.generated, files) {
		return "", nil
	}
	out, err := run()
	if t.generated = files; err != nil {
		t.generated = nil
	}
	return out, err
}

// turn waits until the programs that come before this one have started. One of
// them may have to build again for that.
func (t *team) turn(r *runner) (waited bool, err error) {
	if t == nil {
		return false, nil
	}
	first := func() bool {
		before := t.seats[:slices.Index(t.seats, r.seat)]
		return !slices.ContainsFunc(before, func(s *seat) bool { return s.starting })
	}
	t.mu.Lock()
	ready := first()
	t.mu.Unlock()
	if ready {
		return false, nil
	}
	locked := r.locked != nil
	r.unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.mu.Lock()
		defer t.mu.Unlock()
		for !first() {
			t.moved.Wait()
		}
	}()
	err = r.until(done, false, func() {})
	if err == nil && locked {
		err = r.lock(syscall.LOCK_SH, false)
	}
	return true, err
}

// idle is what a program calls that found no change since began. It reports
// whether there is something to patch nonetheless: a change that had to wait.
func (t *team) idle(r *runner, began time.Time) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.due(r.seat) {
		return true
	}
	t.resign(r.seat)
	if len(r.seat.orders) == 0 { // or it may have to take part after all
		r.seat.looked = began
	}
	return false
}

// waits reports whether a program is about to get a change that had to wait.
func (t *team) waits() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.seats, func(s *seat) bool { return !s.gone && t.due(s) })
}

// holds reports whether a program can take a change that others have to take first.
func (t *team) holds(r *runner) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return r.seat.waits
}

func (t *team) due(s *seat) bool {
	if !s.r.alive || !s.waits && !s.blocks {
		return false
	}
	if h := &s.r.hold; h.on && !h.now && len(h.files) > 0 {
		if len(diff(s.r.seen, fresh(s.r.s.Files()))) > 0 {
			return false // it comes together with those
		}
	}
	if t.save != nil {
		return t.save.part(s) != nil
	}
	blocked := false
	for _, o := range t.seats {
		if o != s && !o.gone && !o.ready.IsZero() && o.fresh {
			return true
		}
		blocked = blocked || o.blocks && !o.gone
	}
	return !blocked
}

// join reports whether a program can handle a save now. That is so once every
// other one has looked for changes too.
func (t *team) join(r *runner, now map[string]string, fresh bool) bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := r.seat
	if t.save != nil {
		p := t.save.part(s)
		if p == nil || p.started || p.finished {
			return false
		}
		t.enter(p)
		return true
	}
	if s.ready.IsZero() || !maps.Equal(s.now, now) {
		s.ready, s.now = time.Now(), maps.Clone(now)
	}
	s.fresh = fresh
	v := &save{over: make(chan struct{})}
	fresh = false
	for _, o := range t.seats {
		switch {
		case o.gone:
		case !o.ready.IsZero():
			v.parts = append(v.parts, &part{seat: o})
			fresh = fresh || o.fresh
		case o.starting || !o.looked.After(s.ready):
			t.wake(s)
			return false
		}
	}
	if fresh {
		t.group.Forget()
	}
	t.save = v
	t.enter(v.part(s))
	t.wake(s)
	return true
}

// enter starts a program's part. The lock is held.
func (t *team) enter(p *part) {
	p.started = true
	p.r.s.Rebuilds = p.r.command != "" || len(t.save.parts) > 1
	p.r.s.Strict = p.blocks
}

// gate lets a save into a program when all others can take it as well. They
// meet twice: a program may stand still in hotcraft_frame() before the last
// time, and it shouldn't do that while others compile.
func (t *team) gate(ctx context.Context, r *runner, last bool) error {
	defer context.AfterFunc(ctx, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.moved.Broadcast()
	})()
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.save
	me := v.part(r.seat)
	if me == nil || !me.started {
		return nil
	}
	me.arrived++
	t.moved.Broadcast()
	for slices.ContainsFunc(v.parts, func(p *part) bool { return p.arrived < me.arrived && !p.finished }) {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		t.moved.Wait()
	}
	h := &heldBack{}
	for _, p := range v.parts {
		if p.out == nil || p.out.err == nil || p.passed || errors.Is(p.out.err, session.ErrNothing) {
			continue
		}
		if errors.Is(p.out.err, session.ErrStale) {
			return session.ErrStale
		}
		h.by = append(h.by, p.r.name)
	}
	if len(h.by) > 0 {
		return h
	}
	me.passed = last
	return nil
}

// finish waits until all programs are done with the save, and then tells about
// it once for all of them. It reports false if the caller has to do that.
func (t *team) finish(r *runner, o *attempt) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	v, facts := t.save, r.facts()
	p := v.part(r.seat)
	p.out, p.finished = o, true
	t.finished()
	t.mu.Unlock()
	for {
		select {
		case <-v.over:
			return true
		case c := <-r.control.Asks():
			t.mu.Lock() // or another program may be telling what came of it
			c.Answer(r.status(c.Request, facts))
			t.mu.Unlock()
		}
	}
}

// finished ends the save if this was the last program. The lock is held.
func (t *team) finished() {
	v := t.save
	defer t.moved.Broadcast()
	if slices.ContainsFunc(v.parts, func(p *part) bool { return !p.finished }) {
		return
	}
	for _, p := range v.parts {
		p.ready = time.Time{}
	}
	told := slices.DeleteFunc(slices.Clone(v.parts), func(p *part) bool {
		if p.out != nil && errors.Is(p.out.err, session.ErrNothing) {
			p.waits, p.blocks = false, false
			return true
		}
		return p.out == nil || errors.Is(p.out.err, session.ErrStale)
	})
	for _, p := range told {
		if p.r.first != nil {
			f := v.part(p.r.first.seat)
			p.out.follows = f != nil && f.out != nil && p.r.first.refused(f.out.err)
		}
		p.waits = errors.As(p.out.err, new(*heldBack))
		p.blocks = p.out.err != nil && !p.waits && len(v.parts) > 1
	}
	tell(told)
	for _, p := range told {
		p.told = p.r.result
	}
	t.save = nil
	close(v.over)
	t.wake(nil)
}

// tell says what a save led to: once, if it is the same for several programs.
func tell(parts []*part) {
	var patched, waiting []string
	var by *heldBack
	same, news := true, false
	took := time.Duration(0)
	for _, p := range parts {
		r := p.r
		switch {
		case errors.As(p.out.err, &by):
			waiting = append(waiting, r.name)
			for f := range p.out.changed {
				news = news || p.files[f]
			}
		case p.out.err == nil && len(p.out.res.Patched) > 0:
			took = max(took, p.out.took)
			patched = append(patched, list(p.out.res.Patched, r.verbose))
			same = same && patched[0] == patched[len(patched)-1]
		case p.out.err != nil:
			news = news || !p.out.repeated
		}
	}
	if len(patched) > 0 {
		var where []string
		for _, p := range parts {
			if p.out.err == nil && len(p.out.res.Patched) > 0 {
				who := p.r.name + strings.Replace(also(p.out.res), " · ", ", ", 1) + p.r.moved(p.out.res)
				if !same {
					who = list(p.out.res.Patched, p.r.verbose) + " in " + who
				}
				where = append(where, who)
			}
		}
		if same {
			write("✓", fmt.Sprintf("patched %s in %s · %dms", patched[0], strings.Join(where, ", "), took.Milliseconds()))
		} else {
			write("✓", fmt.Sprintf("patched %s · %dms", strings.Join(where, "; "), took.Milliseconds()))
		}
	}
	apart(parts)
	nothing := false // changed in one of them, and that was said
	mistakes, advised := map[string]bool{}, false
	for _, p := range parts {
		r, o := p.r, p.out
		var ce *session.CompileError
		switch {
		case o.repeated:
			r.control.Emit(r.outcome(nil, o.err, o.changed, o.took))
		case errors.Is(o.err, session.ErrWaiting):
			r.untilFrame(o)
		case errors.As(o.err, new(*heldBack)):
			r.quietly(silent, func() { r.tell(r.outcome(nil, o.err, o.changed, o.took), "·", "%v", o.err) })
		case o.err == nil && (len(o.res.Patched) > 0 || idle(r, o.res) && (len(patched) > 0 || nothing)):
			r.quietly(details, func() { r.report(o.res, nil, o.changed, o.waited, o.took) })
		case errors.As(o.err, &ce) && mistakes[o.err.Error()]:
			r.quietly(silent, func() { r.report(nil, o.err, o.changed, o.waited, o.took) })
		case r.refused(o.err):
			r.refuse(o)
		default:
			r.report(o.res, o.err, o.changed, o.waited, o.took)
			nothing = nothing || o.err == nil && idle(r, o.res)
			if o.err != nil && ce == nil {
				r.advised, advised = r.advised || advised, true
			}
		}
		if ce != nil {
			mistakes[o.err.Error()] = true
		}
		if o.err != nil && p.passed {
			r.say("!", "the other programs have the change already")
		}
	}
	if len(waiting) > 0 && news {
		write("·", fmt.Sprintf("%s: %v", strings.Join(waiting, ", "), by))
	}
}

// apart leaves out that a program hasn't loaded a file that another one has.
func apart(parts []*part) {
	away := map[*part][]string{}
	for _, p := range parts {
		if p.out.err == nil {
			away[p] = p.out.res.Away
		}
	}
	for p, files := range away {
		p.out.res.Away = slices.DeleteFunc(slices.Clone(files), func(f string) bool {
			return slices.ContainsFunc(parts, func(o *part) bool {
				there, ok := away[o]
				return ok && o.files[f] && !slices.Contains(there, f)
			})
		})
	}
}

// idle reports whether a save did nothing at all.
func idle(r *runner, res *session.Result) bool {
	return len(res.Patched)+len(res.Moved)+len(res.Set) == 0 && res.Stays == "" && len(r.notes(res)) == 0
}

// watching tells the team which files a program is built from.
func (t *team) watching(r *runner, files []string) {
	if t == nil {
		return
	}
	set := make(map[string]bool, len(files))
	for _, f := range files {
		set[f] = true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r.seat.files = set
}

// foreign keeps the files that no program is built from. Only the first one
// that still runs has to mention them.
func (t *team) foreign(r *runner, files map[string]bool) map[string]bool {
	if t == nil {
		return files
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := maps.Clone(files)
	first := true
	for _, s := range t.seats {
		if s == r.seat {
			break
		}
		first = first && s.gone
	}
	maps.DeleteFunc(out, func(f string, _ bool) bool { return !first || t.uses(f) })
	return out
}

// has reports whether one of the programs is built from a file.
func (t *team) has(f string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.uses(f)
}

func (t *team) uses(f string) bool {
	return slices.ContainsFunc(t.seats, func(s *seat) bool { return !s.gone && s.files[f] })
}

// speaks reports whether a program is the first one that runs its executable.
func (t *team) speaks(r *runner) bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.seats {
		if !s.gone && s.r.exe == r.exe {
			return s == r.seat
		}
	}
	return true
}

// quietly has a program say less during f.
func (r *runner) quietly(how int, f func()) {
	defer func(was int) { r.hush = was }(r.hush)
	r.hush = max(r.hush, how)
	f()
}

const (
	loud    = iota
	details // without what happened: that is said for all programs together
	silent
)

func (r *runner) say(mark, format string, args ...any) {
	if text := fmt.Sprintf(format, args...); r.hush < silent {
		write(mark, r.label(text))
		r.heard(mark, text)
	}
}

func (r *runner) write(mark, text string) {
	if r.hush == loud {
		write(mark, r.label(text))
	}
}

// label says which program a text is about, if there are several.
func (r *runner) label(text string) string {
	if r.team == nil {
		return text
	}
	return r.name + ": " + text
}
