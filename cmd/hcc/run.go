package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/attach"
	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/config"
	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/record"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// patience is how long a program may take to end before it is killed.
const patience = 3 * time.Second

// runner runs the program and brings it up to date on every save.
type runner struct {
	db      string
	from    string    // the folder of the build, if it isn't that of db
	command string    // builds the program; empty if hotcraft shouldn't
	began   time.Time // the first build, if it is done already
	verbose bool
	exe     string           // the program; empty if that is the command
	args    []string         // the command and its arguments
	given   []string         // the arguments, if no -- was before them
	and     [][]string       // the same of the other programs
	ready   func()           // called once the program runs; may be nil
	rec     *record.Recorder // of the build, if there is no compile_commands.json
	pid     int              // of a program that ran before, or 0
	target  *attach.Target

	team     *team   // of the programs that run with this one, or nil
	first    *runner // of the same program, if this one is for another instance
	firstPID uint64  // its process
	more     *instances
	tried    time.Time     // when the last restart was over
	mixed    chan struct{} // gets one when a fork runs new code with an old library
	name     string
	seat     *seat
	hush     int      // see quietly
	locked   *os.File // the build folder

	settings config.Settings
	base     string          // the folder where the build command runs; empty for here
	unmade   map[string]bool // saved, but the generate command failed
	informer informer

	s    *session.Session
	came func()      // called when a program comes that a script starts
	here chan func() // see onMain
	life
	launch

	seen    map[string]string // the files as they were last handled
	owed    map[string]bool   // files that only a restart which failed has handled
	doubted map[string]bool   // files that the last build may not have as they are
	writes  map[string]bool   // files that changed in one build after the other, so it may write them itself
	blamed  bool              // the last restart that failed told of a mistake
	starts  int               // how often the program was started
	stuck   *stuck
	quiet   int                  // the news that was looked at without finding a change, or 0
	other   [2]map[string]string // files of other programs: as last mentioned, and a moment ago
	term    chan os.Signal
	intr    chan os.Signal
	quit    chan os.Signal // Ctrl-\
	up      bool           // the first start is over
	vacant  bool           // no program ran when the work under way began
	tty     *terminal

	control  *control.Server
	latest   control.Event       // the last one that isn't only a message
	result   outcome             // of the last save or restart
	standing control.Diagnostics // mistakes in the source as it was last seen
	building bool                // a new build, to restart with
	loop     bool                // the restart is only for a call that doesn't return
	hold     hold

	asked *control.Call    // waits until the program was left alone for a moment
	calm  <-chan time.Time // when it was
	turn  turn

	noticed time.Time // when a save was first seen
	looked  time.Time // when old code was last looked for
	told    bool      // about pausing with signals
	advised bool      // about -build
	patient bool      // hcc said that it isn't ready for a save
	behind  bool      // the program lacks changes that it had before
	ahead   bool      // hcc said that the program on disk is older, or needn't
	warned  string    // about the kind of build
	missed  string    // the last warning about files without a command
	brought string    // what was said about loaded libraries since the last save
	unfit   uint64    // the process id of a program with a library that may not fit it
	early   time.Time // when a library came that waits for a save which others keep out
	mode    *terminal // the terminal's, when it crashed
}

// life is of the command that runs, and of its program. It is empty once they
// have ended.
type life struct {
	started  bool             // the command is running
	alive    bool             // so is the program
	late     <-chan time.Time // when it should have come
	crashes  []*session.Crash // threads that wait after a crash
	hopeless *session.Crash   // a crash that the program is ending of
	kill     <-chan time.Time // when to kill it
	held     bool             // hcc said that a debugger is in the way of that
	killed   bool             // hcc said that it did
}

// launch is what belongs to one start of the command.
type launch struct {
	quitAt  time.Time // when Ctrl-\ was pressed for the running program
	ordered bool      // SIGTERM was passed on to the program
	visit
}

// visit is what belongs to one start of the program. A script may start it more
// than once.
type visit struct {
	waiting bool     // for the program to call hotcraft_frame()
	refusal *refusal // of the last save, while its restart is under way or put off
	after
	without without // the patches
}

// ended ends the run with an exit status.
type ended struct{ code int }

func (e ended) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func (r *runner) run() (int, error) {
	defer r.informer.start()()
	code, err := r.closed(r.watch())
	r.letGo()
	r.close()
	return code, err
}

func (r *runner) close() {
	r.unlock()
	if r.s != nil {
		r.s.Close()
	}
	if r.target != nil {
		r.target.Close()
	}
}

// closed tells watchers that the run is over, and returns the exit status.
func (r *runner) closed(err error) (int, error) {
	if r.s != nil && r.pid == 0 && r.first == nil && len(r.s.Patched()) > 0 && !r.s.Rebuilt() {
		r.unbuilt()
	}
	var e ended
	over := control.Event{Event: "exited", Code: &e.code}
	if !errors.As(err, &e) && err != nil {
		e.code, over.Message = 1, err.Error()
	}
	r.control.Emit(over)
	r.control.Close()
	if errors.As(err, &e) {
		return e.code, nil
	}
	return 0, err
}

// unbuilt says once that the program's file lacks changes.
func (r *runner) unbuilt() {
	if !r.ahead {
		r.ahead = true
		r.say("·", "%s on disk is still the old build: build it yourself before you run it without hcc", r.exe)
	}
}

func (r *runner) watch() error {
	if err := r.open(); err != nil {
		return err
	}
	if err := ready(r); err != nil {
		return err
	}
	if err := r.begin(); err != nil {
		return err
	}
	r.unlock()
	return r.attend()
}

// open is what comes first of all.
func (r *runner) open() error {
	if r.term == nil {
		r.listen()
	}
	if r.pid != 0 {
		var err error
		if r.target, err = attach.Open(r.pid); err != nil {
			return err
		}
		r.args, r.advised = []string{r.target.Exe}, true
	} else {
		r.tty = openTerminal()
	}
	if r.exe == "" {
		r.exe = r.args[0]
	}
	return nil
}

// ready gets everything done that comes before the programs start. One build
// is for all of them.
func ready(rs ...*runner) error {
	first := rs[0]
	first.keep()
	for before := []string(nil); ; {
		var late []string // saved during the build, so it may be in it or not
		for _, r := range rs {
			if r != first {
				r.began = first.began
				if first.rec != nil {
					r.db, r.from, r.rec = first.db, first.from, first.rec
				}
			}
			err := r.prepare()
			var old *session.Outdated
			if errors.As(err, &old) && first.command != "" && before == nil && changedAfter(old.Files[0], first.began) {
				late = old.Files
				break
			} else if err != nil {
				return err
			}
			late = append(late, slices.DeleteFunc(r.s.Saved(r.began), r.s.Generated)...)
		}
		if first.command == "" || len(late) == 0 {
			break
		}
		slices.Sort(late)
		if late = slices.Compact(late); within(late, before) {
			rewritten(say, late)
			for _, r := range rs {
				r.doubted = map[string]bool{}
				for _, f := range late {
					r.doubted[f] = true
				}
				r.owed, r.writes = maps.Clone(r.doubted), maps.Clone(r.doubted)
			}
			break
		}
		say("·", "a file was saved during the build")
		for _, r := range rs {
			if r.s != nil {
				r.s.Discard(late)
				r.discardMissing()
				r.s.Close()
			}
			r.s, r.began = nil, time.Time{}
		}
		before = late
	}
	for _, r := range rs {
		r.s.Doubt(r.doubted, stamps(r.s.Files()), r.began)
		r.equip()
	}
	return nil
}

func changedAfter(file string, t time.Time) bool {
	fi, err := os.Stat(file)
	return err == nil && fi.ModTime().After(t)
}

func (r *runner) equip() (undo func()) {
	r.s.Rebuilds = r.command != ""
	r.s.Brought = func(res *session.Result, err error, took time.Duration) {
		r.onMain(func() { r.library(res, err, took) })
	}
	if r.verbose {
		r.s.Notice = func(text string) { r.anytime("·", text) }
	}
	r.s.Warn = func(text string) { r.anytime("!", text) }
	r.mixed = make(chan struct{}, 1)
	r.s.Loner = func(pid int, why error, mixed bool) {
		if !mixed {
			r.anytime("!", fmt.Sprintf("pid %d, which the program forked, runs old code: %v", pid, why))
			return
		}
		r.anytime("!", fmt.Sprintf("pid %d, which the program forked, runs new code with an old library: %v", pid, why))
		select {
		case r.mixed <- struct{}{}:
		default:
		}
	}
	var err error
	if r.control, err = control.Listen(r.s.Dir()); err != nil {
		r.say("!", "hcc status and hcc restart can't reach this program: %v", err)
	} else {
		r.control.Call(r.name)
	}
	r.seen, r.other[0] = stamps(r.s.Files()), stamps(r.others())
	for _, f := range r.s.Changed() {
		r.seen[f] = ""
	}
	return hear(r)
}

func (r *runner) heard(mark, text string) {
	kind := "message"
	if mark == "!" {
		kind = "warning"
	}
	r.control.Emit(control.Event{Event: kind, Mark: mark, Message: text})
}

// anytime is say for when the runner may be busy.
func (r *runner) anytime(mark, text string) {
	label := text
	if name := r.control.Name(); name != "" {
		label = name + ": " + text
	}
	write(mark, label)
	r.heard(mark, text)
}

// mix is for a fork that would need the library's new code, which only a build
// brings.
func (r *runner) mix() error {
	const why = "a library that a fork loads itself can't be patched"
	switch {
	case !r.alive || !r.s.Conn.Forks.AnyMixed():
		return nil
	case r.command != "" && !r.hold.on:
		r.tell(control.Event{Event: "restarting", Reasons: []string{why}, Diagnostics: r.standing}, "↻", "a restart is needed\n%s", why)
		return r.rebuild(time.Now())
	}
	r.say("·", "%s: build it, and start the program again", why)
	return nil
}

func (r *runner) begin() error {
	if err := r.start(func() {
		r.addNew()
		r.watching(0, "watching %s · pid %d", count(len(r.seen), "file"), r.s.Conn.PID)
		r.warn()
		if r.ready != nil {
			r.ready()
		}
	}); err != nil {
		return err
	}
	if r.hold.on {
		r.pause()
	}
	return nil
}

// attend handles all that happens until the run is over.
func (r *runner) attend() error {
	r.up = true
	tick := newBeat(r.pace())
	defer tick.Stop()
	for {
		if err := r.postponed(); err != nil {
			return err
		}
		tick.set(r.pace())
		look, learned := r.look, r.s.Learned()
		if r.ordered { // a save could start the program again
			look, learned = r.farewell, nil
		}
		select {
		case err := <-r.done():
			if err := r.over(err); err != nil {
				return err
			}
			r.team.back(r)
		case v := <-r.visits():
			if err := r.enter(v); err != nil {
				return err
			}
		case <-r.leaves():
			if err := r.left(); err != nil {
				return err
			}
		case v := <-r.further():
			r.invite(v)
		case <-r.mixed:
			if err := r.mix(); err != nil {
				return err
			}
		case err := <-r.prepared():
			r.admit(err)
		case <-r.leftAlone():
			r.wait(func() { r.s.Ran() }) // see detach
			return ended{0}
		case <-r.late:
			r.absent("hasn't started %s yet")
		case sig := <-r.term:
			if r.pid != 0 {
				return r.detach(sig)
			}
			if !r.started {
				return ended{128 + int(sig.(syscall.Signal))}
			}
			if len(r.crashes) > 0 {
				return r.leave(sig.(syscall.Signal))
			}
			r.obey(sig)
		case <-r.kill:
			r.overdue()
		case sig := <-r.intr:
			if r.pid != 0 {
				return r.detach(sig)
			}
			if !r.started {
				return ended{128 + int(syscall.SIGINT)}
			}
			if len(r.crashes) > 0 {
				return r.leave(syscall.SIGINT)
			}
			r.drop()
		case <-r.quit:
			r.quitAt = time.Now()
			if err := r.restart(); err != nil {
				return err
			}
		case n := <-r.loads():
			if err := r.loaded(n); err != nil {
				return err
			}
		case c := <-r.control.Calls():
			if err := r.answer(c); err != nil {
				return err
			}
			if err := look(); err != nil { // many calls would put off the tick for good
				return err
			}
		case o := <-r.team.orders(r):
			if err := r.serve(o); err != nil {
				return err
			}
		case <-r.calm:
			r.calmed(nil)
		case <-learned:
			if err := r.learn(); err != nil {
				return err
			}
		case <-r.team.nudges(r):
			if err := look(); err != nil {
				return err
			}
		case <-watched().Soon:
			r.team.nudge(r)
			if err := look(); err != nil {
				return err
			}
		case <-tick.C:
			tick.came()
			r.home() // the next save says why it can't be made
			if err := look(); err != nil {
				return err
			}
		}
	}
}

// farewell has a program that was told to end not wait for hcc.
func (r *runner) farewell() error {
	r.team.retire(r)
	if r.alive {
		r.crashed()
		r.wait(r.s.GiveUp)
	}
	return nil
}

// learn takes over what hcc found out about the program while that ran.
func (r *runner) learn() error {
	var err error
	t := time.Now()
	if r.wait(func() { err = r.s.Learn() }); errors.Is(err, errStopped) {
		return nil
	}
	r.addNew()
	if re := new(link.Restart); errors.As(err, &re) {
		why := strings.Join(re.Reasons, "\n")
		if r.command != "" && !r.hold.on {
			r.tell(control.Event{Event: "restarting", Reasons: re.Reasons}, "↻", "a restart is needed\n%s", why)
			return r.again(t)
		}
		r.tell(control.Event{Event: "refused", Reasons: re.Reasons}, "↻", "%s\n%s", r.anew(), why)
		r.suggest(re)
		return nil
	} else if err != nil {
		r.report(nil, err, nil, 0, time.Since(t))
		return nil
	}
	if r.warn(); r.verbose {
		r.say("·", "compiled every file once: from now on a save only needs its own compile")
	}
	return nil
}

func (r *runner) suggest(why error) {
	var re *link.Restart
	if r.advised || r.command != "" || errors.As(why, &re) && re.Futile() {
		return
	}
	r.advised = true
	r.say("·", "hcc restarts the program itself if you start it with -build CMD, where CMD builds the program")
}

// detach ends the run without the program, which hotcraft didn't start.
func (r *runner) detach(sig os.Signal) error {
	select {
	case r.term <- sig: // see pass
	default:
	}
	r.wait(func() { r.s.Ran() }) // after a count, hcc can only attach again if the code is as before
	r.say("·", "pid %d goes on with the code it has now", r.pid)
	return ended{0}
}

func (r *runner) prepare() error {
	if r.command != "" && r.began.IsZero() { // of a team, that is the first one
		if err := r.record(); err != nil {
			return err
		}
		r.began = time.Now()
		r.say("›", "building: %s", r.command)
		if _, err := r.build(true); errors.As(err, &ended{}) {
			return err
		} else if err != nil {
			return fmt.Errorf("the build failed: %w", err)
		}
	}
	command, err := r.locate()
	if err != nil {
		return err
	}
	if one, err := os.Stat(command); err != nil {
		return err
	} else if other, err := os.Stat(r.exe); !r.script() || err == nil && os.SameFile(one, other) {
		r.exe = command
	} else if by := shielded(command); by != "" {
		return fmt.Errorf("macOS doesn't let %s pass hotcraft on to what it starts. %s", by, unshield)
	}
	r.args[0] = command
	r.findCommands()
	var s *session.Session
	err = r.during(nil, func(ctx context.Context) (err error) {
		s, err = r.team.prepare(ctx, r)
		return err
	})
	if err != nil {
		var old *session.Outdated
		if r.pid != 0 && errors.As(err, &old) {
			return fmt.Errorf("%s is newer than the running program. Build it, start it again, and attach to that", old.Files[0])
		}
		return r.advise(err)
	}
	r.s, s.Inputs = s, r.settings.Inputs()
	return nil
}

// beat tells when to look again. Nothing puts that off, such as a program that
// loads libraries all the time.
type beat struct {
	*time.Timer
	due time.Time
}

func newBeat(every time.Duration) *beat {
	return &beat{time.NewTimer(every), time.Now().Add(every)}
}

func (b *beat) set(every time.Duration) {
	if due := time.Now().Add(every); b.due.IsZero() || due.Before(b.due) {
		b.due = due
		b.Reset(every)
	}
}

func (b *beat) came() { b.due = time.Time{} }

// pace returns how long to wait until the next look, if no file changes.
func (r *runner) pace() time.Duration {
	if r.quiet == 0 || r.waiting {
		return 20 * time.Millisecond
	}
	return watched().Pace()
}

// warn says so if the program isn't a debug build. More saves are refused then.
func (r *runner) warn() {
	r.warnMissing()
	text := ""
	if o := r.s.Unfit(); o != nil {
		var lines []string
		if len(o.Optimised) > 0 {
			lines = append(lines, fmt.Sprintf("%s, so a change gets into every function that a compiler copied the code to. hcc patches all of them, or refuses the save if one can't be replaced, such as main() while it runs", built(o)))
		}
		if len(o.Lost) > 0 {
			lines = append(lines, fmt.Sprintf("the static functions and variables of %s can't be found, so saves that need them will be refused", files(o.Lost, o.Of, true)))
		}
		text = strings.Join(append(lines, debugBuild(r.folder(), o)), "\n")
	}
	if b := r.s.Blocked(); len(b) > 0 {
		text = strings.TrimSpace(text + "\n" + strings.Join(b, "\n"))
	}
	if text != "" && text != r.warned {
		r.say("!", "%s", text)
	}
	r.warned = text
}

// files names some of the files of a program.
func files(paths []string, of int, whole bool) string {
	var names []string
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	if n := len(names); whole && n > 1 {
		if n == of {
			return "the program"
		}
		return fmt.Sprintf("%d of %d files (%s)", n, of, list(names, false))
	}
	return list(names, false)
}

// built says which files are optimised.
func built(o *session.Unfit) string {
	who, is := files(o.Optimised, o.Of, true), "is"
	if n := len(o.Optimised); n > 1 && n < o.Of {
		is = "are"
	}
	return fmt.Sprintf("%s %s built with %s", who, is, strings.Join(o.Options, " and "))
}

// debugBuild says how to get a build that hotcraft can work with.
func debugBuild(db string, o *session.Unfit) string {
	dir := folder(db)
	cache, err := os.ReadFile(filepath.Join(dir, "CMakeCache.txt"))
	switch {
	case err == nil && !bytes.Contains(cache, []byte("\nCMAKE_BUILD_TYPE:STRING=Debug\n")):
		return fmt.Sprintf("Switch to a debug build with cmake -DCMAKE_BUILD_TYPE=Debug %s, then build it again", dir)
	case len(o.Lost) == 0:
		return "More saves work if you build with -O0"
	case len(o.Optimised) == 0:
		return "Build with -g, and without -flto"
	}
	return "Build with -g -O0, and without -flto"
}

// folder is the one that the -p option means.
func folder(db string) string {
	if filepath.Ext(db) == ".json" {
		return filepath.Dir(db)
	}
	return db
}

// script reports whether the command isn't the program, but starts it.
func (r *runner) script() bool { return r.exe != r.args[0] }

// done gets a value when the running command ends.
func (r *runner) done() chan error {
	if !r.started {
		return nil
	}
	return r.s.Done
}

func (r *runner) loads() <-chan uint32 {
	if !r.alive {
		return nil
	}
	return r.s.Loads()
}

// start starts the program, and calls came once it runs. If it ends at once,
// that isn't an error, unless the run is over.
func (r *runner) start(came func()) error {
	if r.pid != 0 {
		err := r.during(nil, func(ctx context.Context) error { return r.s.Attach(ctx, r.target) })
		if err != nil {
			return err
		}
		if r.verbose {
			r.say("·", "the program stood still for %v while a thread started for the agent", r.target.Stopped.Round(time.Microsecond))
		}
		r.started, r.alive = true, true
		go r.insist()
		came()
		return nil
	}
	r.tty.restore()
	r.launch = launch{}
	err := r.during(nil, func(ctx context.Context) error { return r.s.Start(ctx, r.args) })
	if errors.Is(err, session.ErrEnded) {
		err := <-r.s.Done
		if p := r.s.Cmd.ProcessState; p != nil && p.Exited() {
			mark := "✗"
			if p.Success() {
				mark = "·"
			}
			say(mark, "the program ended before hcc could connect to it: %v", p)
		}
		return r.over(err)
	} else if err != nil {
		return err
	}
	r.started = true
	r.starts++
	if r.script() {
		r.came, r.late = came, time.After(10*time.Second)
		r.tell(control.Event{Event: "starting"}, "·", "waiting for %s to start %s", r.args[0], r.exe)
		return nil
	}
	r.alive = true
	came()
	return nil
}

func (r *runner) absent(yet string) {
	r.say("!", "%s "+yet+", or it did so without %s and HOTCRAFT_SOCKET, which hcc has set for it", r.args[0], r.exe, session.Preload())
	r.team.here(r)
}

// visits gets the program each time that the script starts it.
func (r *runner) visits() <-chan *session.Visit {
	if !r.started || !r.script() {
		return nil
	}
	return r.s.Visits()
}

func (r *runner) enter(v *session.Visit) error {
	r.alive, r.late, r.visit = false, nil, visit{}
	r.lost()
	plain := r.s.Deoptimized()
	if v.New {
		err := r.during(nil, func(ctx context.Context) error {
			_, err := r.read(ctx)
			return err
		})
		if err != nil {
			v.Refuse()
		}
		if errors.Is(err, errStopped) {
			return nil
		} else if err != nil {
			r.tell(control.Event{Event: "error"}, "✗", "%v; the program goes on without hcc", err)
			return nil
		}
		r.hold.texts = map[string]text{} // the build may have others
	}
	var err error
	if r.wait(func() { err = r.s.Enter(v) }); errors.Is(err, errStopped) {
		return nil
	} else if err != nil {
		select {
		case <-r.s.Over():
			return r.left()
		case <-time.After(200 * time.Millisecond):
			r.tell(control.Event{Event: "error"}, "✗", "%v; the program goes on without hcc", err)
			return nil
		}
	}
	r.alive, r.behind = true, r.s.Behind()
	r.addNew()
	if r.came != nil {
		r.came()
		r.came = nil
	} else {
		r.watching(time.Since(v.Came), "%s started the program again · pid %d", r.args[0], r.s.Conn.PID)
		r.warn()
	}
	r.usual(plain)
	r.team.back(r)
	if r.behind && len(r.hold.files) > 0 {
		r.say("·", "it runs without the earlier changes until hcc patch brings all of them")
	}
	return nil
}

// leaves is closed when the program ends that a script started.
func (r *runner) leaves() <-chan struct{} {
	if !r.alive {
		return nil
	}
	return r.s.Over()
}

// left handles that. The script often ends with it, and has the exit status.
func (r *runner) left() error {
	r.alive = false
	select {
	case err := <-r.s.Done:
		return r.over(err)
	case v := <-r.visits():
		return r.enter(v)
	case <-time.After(time.Second):
		r.lost()
		if r.more.count() > 0 {
			r.tell(control.Event{Event: "starting"}, "·", "the program ended")
			return nil
		}
		or, next := "", "the next save"
		if r.hold.on {
			next = "hcc restart"
		}
		if r.command != "" {
			or = ", or with " + next + ", which builds and starts all of it again"
		}
		r.tell(control.Event{Event: "starting"}, "·", "the program ended. hcc goes on when %s starts it again%s", r.args[0], or)
		return nil
	}
}

// lost says so if the program ended after a crash, and the script goes on.
func (r *runner) lost() {
	if c := r.hopeless; c != nil {
		r.tell(control.Event{Event: "crashed", Signal: c.Signal.String()}, "✗", "%s\nIt can't go on: %s", what(c, r.verbose), c.Hopeless)
	}
	r.crashes, r.hopeless = nil, nil
}

// over handles the end of the program. The run is over too, unless it crashed
// and hotcraft can build it again.
func (r *runner) over(err error) error {
	waited, hopeless := r.crashes, r.hopeless
	r.life = life{}
	if r.first != nil {
		return r.departed(hopeless)
	}
	if r.pid != 0 {
		r.say("·", "the program ended")
	}
	var ee *exec.ExitError
	if errors.Is(err, pause.ErrHeld) {
		r.say("·", "%v", err)
		return ended{128 + int(syscall.SIGKILL)}
	} else if !errors.As(err, &ee) {
		if err != nil {
			return err
		}
		if r.came != nil {
			r.absent("ended without starting %s")
		}
		return ended{0}
	}
	ws, _ := ee.Sys().(syscall.WaitStatus)
	sig := ws.Signal()
	if s := syscall.Signal(ee.ExitCode() - 128); r.script() && (crash(s) || s == syscall.SIGQUIT) {
		sig = s // a shell reports a signal that way
	}
	if sig < 0 {
		return ended{ee.ExitCode()}
	}
	if sig == syscall.SIGKILL && hopeless != nil {
		sig = hopeless.Signal // it had that long to die of the crash
	}
	r.tty.restore() // it had no chance to
	starts := r.command != "" && !r.ordered
	if sig == syscall.SIGQUIT && !r.ordered && r.pressed() {
		return nil
	}
	e := control.Event{Event: "crashed", Signal: sig.String()}
	switch {
	case crash(sig) && starts && hopeless != nil:
		return r.failed(e, "%s\nIt can't go on: %s. %s starts it again", what(hopeless, r.verbose), hopeless.Hopeless, whatNext(r.hold.on, "The next save"))
	case crash(sig) && starts:
		return r.failed(e, "the program crashed (%v). %s starts it again", sig, whatNext(r.hold.on, "The next save"))
	case crash(sig) && hopeless != nil:
		r.tell(e, "✗", "%s\nIt can't go on: %s", what(hopeless, r.verbose), hopeless.Hopeless)
	case len(waited) > 0 && !starts:
		sig = waited[0].Signal
	case crash(sig):
		r.tell(e, "✗", "the program crashed (%v)", sig)
	case sig != syscall.SIGINT && !r.ordered:
		r.say("✗", "a signal ended the program (%v)", sig)
	}
	return ended{128 + int(sig)}
}

// ending handles the end of the program if that just happened. Ctrl-\ reaches
// it and hcc together, so after that it gets some time.
func (r *runner) ending() error {
	wait := 20 * time.Millisecond
	if time.Since(r.quitAt) < 10*time.Second {
		wait = time.Second
	}
	select {
	case err := <-r.done():
		return r.over(err)
	case <-r.leaves():
		return r.left()
	case <-time.After(wait):
		return nil
	}
}

func crash(sig syscall.Signal) bool {
	switch sig {
	case syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGILL, syscall.SIGFPE, syscall.SIGABRT, syscall.SIGTRAP, syscall.SIGSYS:
		return true
	}
	return false
}

// look handles a save, if there was one.
func (r *runner) look() error {
	began := time.Now()
	if r.started && !r.alive && (r.command == "" || r.came != nil || r.more.count() > 0) {
		r.team.idle(r, began)
		return nil // what is saved now goes into the program when it comes
	}
	if r.alive {
		if r.crashed(); r.hopeless != nil {
			r.team.idle(r, began)
			return nil
		}
		for _, f := range r.s.Arrived() {
			r.seen[f], r.quiet = "", 0
		}
	}
	now, changed := r.seen, map[string]bool{}
	news := watched().News()
	if news != r.quiet || len(r.s.Removed()) > 0 {
		r.quiet = 0
		now = stamps(r.s.Files())
		r.s.Miss(now)
		if changed = r.changes(now); len(changed) > 0 && len(r.owed) > 0 {
			r.recall()
			changed = r.changes(now)
		}
		changed = r.collect(now, changed)
	}
	held := len(changed) == 0 && r.behind && len(r.hold.files) == 0
	if len(changed) == 0 && !held && r.waiting {
		r.wait(func() { held = r.s.Held() })
	}
	own := len(changed) > 0 || held
	if !own && r.loose() {
		return r.again(began)
	}
	if !own && !r.team.idle(r, began) {
		if r.quiet == 0 && !r.elsewhere() {
			r.quiet = news
		}
		r.unpatched()
		return r.old()
	}
	held = len(changed) == 0
	t0 := time.Now()
	if r.noticed.IsZero() {
		r.noticed = t0
	}
	saved := r.noticed
	if !held {
		now, changed = r.settle(now, changed)
	}
	if !r.alive && len(r.quit) > 0 {
		return nil // it was Ctrl-\, and the restart comes next
	}
	if !held {
		var made bool
		if now, changed, made = r.generate(now, changed); !made {
			return nil
		}
	}
	if r.alive && !r.team.join(r, now, own) {
		return nil // the next look asks again
	}
	r.control.Emit(control.Event{Event: "compiling", Files: slices.Sorted(maps.Keys(changed))})
	if !r.alive {
		r.seen, r.noticed = now, time.Time{}
		r.s.Tell(changed)
		return r.again(saved)
	}
	t0 = time.Now()
	waited := t0.Sub(saved)
	r.noticed = time.Time{}
	var res *session.Result
	err := r.during(now, func(ctx context.Context) (err error) {
		res, err = r.s.Patch(ctx, changed, func() bool { return len(diff(now, fresh(r.s.Files()))) == 0 })
		return err
	})
	did := &attempt{res: res, err: err, changed: changed, waited: waited, took: time.Since(t0)}
	if errors.Is(err, session.ErrStale) {
		r.team.finish(r, did)
		return nil // it still differs from what was seen, so the next look starts over
	} else if errors.Is(err, errStopped) {
		r.team.finish(r, nil)
		return nil
	}
	r.seen, r.brought, r.behind, r.stuck = now, "", false, nil
	r.s.Tell(changed)
	took := did.took
	defer r.addNew()
	if r.crashedUpTo(r.s.Early()); r.hopeless != nil {
		r.team.finish(r, nil)
		return nil
	}
	if r.waiting = errors.Is(err, session.ErrWaiting); r.waiting {
		if r.hold.frame == nil {
			r.hold.frame = map[string]bool{}
		}
		maps.Copy(r.hold.frame, changed)
		if !r.team.finish(r, did) {
			r.untilFrame(did)
		}
		return nil
	}
	r.hold.frame = nil
	last := r.refusal
	r.refusal = nil
	if err == nil && !r.s.Behind() {
		r.unfit = 0
	}
	var again *session.Repeated
	if errors.Is(err, session.ErrNothing) {
		r.control.Emit(r.outcome(&session.Result{}, nil, changed, took))
		r.team.finish(r, did)
		return nil
	} else if errors.As(err, &again) && r.team != nil {
		err = again.Unwrap()
		did.err, did.repeated = err, true
	} else if again != nil && last != nil {
		err = again.Unwrap() // the restart still has to come
	} else if again != nil {
		r.control.Emit(r.outcome(nil, again.Unwrap(), changed, took))
		return nil
	}
	if r.gone(err) {
		if errors.As(err, new(*session.HookEnded)) || errors.As(err, new(*session.SetUpEnded)) {
			r.say("✗", "%v", err)
		}
		r.team.finish(r, nil)
		return nil
	}
	told := r.team.finish(r, did)
	if errors.As(err, new(*heldBack)) || did.repeated {
		return nil
	}
	if r.refused(err) {
		why := reasons(err)
		if !told && (last == nil || !slices.Equal(last.reasons, why)) {
			r.refuse(did)
		}
		if r.addNew(); did.follows {
			return nil
		}
		if r.refusal = last; last == nil && r.team == nil {
			r.refusal = &refusal{reasons: why}
		}
		err := r.again(saved)
		if last != nil || r.refusal != nil && r.refusal.late == nil {
			r.refusal = nil
		}
		return err
	}
	if !told {
		r.report(res, err, changed, waited, took)
	}
	if res != nil {
		for _, b := range res.Behind {
			r.without.tell(b.PID)
		}
	}
	r.follow(res)
	r.wait(r.s.Describe)
	restart := errors.As(err, new(*link.Restart)) || err == nil && res.Stays != "" && !errors.As(res.Why, new(*session.Debugger))
	if len(r.crashes) > 0 && res != nil && len(res.Patched) > 0 {
		if err := r.goOn(func(c *session.Crash) (*session.Way, error) { return r.s.Plan(c, res) }); err != nil && r.command != "" {
			r.tell(control.Event{Event: "restarting", Reasons: []string{err.Error()}, Diagnostics: r.standing}, "↻", "it can't go on with the new code, a restart is needed\n%v", err)
			r.addNew()
			return r.again(saved)
		} else if err != nil {
			r.tell(control.Event{Event: "refused", Reasons: []string{err.Error()}, Diagnostics: r.standing}, "✗", "it can't go on with the new code, %s\n%v", r.anew(), err)
			restart = true
		}
	}
	if len(r.crashes) > 0 {
		r.say("·", "the program still waits")
	}
	if restart {
		r.suggest(err)
	}
	if res != nil && res.Signals != "" && !r.told {
		r.told = true
		r.say("·", "pausing threads with signals (%s): after a patch, waiting calls such as poll may return early", res.Signals)
	}
	return nil
}

// refused reports whether a save needs a restart that hcc can do.
func (r *runner) refused(err error) bool {
	return err != nil && r.command != "" && !errors.As(err, new(*session.CompileError)) && !errors.As(err, new(*session.Debugger))
}

func (r *runner) refuse(d *attempt) {
	e := r.outcome(nil, d.err, d.changed, d.took)
	e.Event = "restarting"
	r.tell(e, "↻", "not patched, a restart is needed\n%s", strings.Join(e.Reasons, "\n"))
}

func (r *runner) untilFrame(d *attempt) {
	r.tell(control.Event{Event: "waiting_for_frame", Files: slices.Sorted(maps.Keys(d.changed))}, "·", "%v", d.err)
}

func (r *runner) others() []string {
	if r.settings.Path == "" {
		return r.s.Others()
	}
	return append(slices.Clone(r.s.Others()), r.settings.Path)
}

// elsewhere says so if a file was saved that the program isn't built from. It
// returns true if one is still being saved.
func (r *runner) elsewhere() bool {
	now := stamps(r.others())
	changed := diff(r.other[0], now)
	if r.s.Lacks() {
		maps.DeleteFunc(changed, func(f string, _ bool) bool { return f != r.settings.Path })
	}
	moving := len(diff(r.other[1], now)) > 0
	if r.other[0] == nil || len(changed) == 0 {
		r.other[0] = now
	} else if !moving && !emptied(changed, now) {
		if changed = r.team.foreign(r, changed); changed[r.settings.Path] {
			set := r.settings.Path
			delete(changed, set)
			r.say("!", "%s changed, and hcc only reads it when it starts. Start hcc again to use the change", filepath.Base(set))
		}
		if len(changed) > 0 {
			r.say("·", "%s: not part of this program", files(slices.Sorted(maps.Keys(changed)), 0, false))
		}
		r.other[0] = now
	}
	r.other[1] = now
	return moving
}

// old looks for functions that go on with their old code, and starts the
// program again if that won't change.
func (r *runner) old() error {
	if !r.alive || len(r.crashes) > 0 || time.Since(r.looked) < session.LookEvery || r.s.Stopped() {
		return nil
	}
	r.looked = time.Now()
	defer r.followUp()
	var old session.Old
	r.wait(func() { old = r.s.Look() })
	if r.s.Ended() {
		return nil
	}
	r.busy = slices.Concat(r.busy, old.Waiting, old.Loops, old.Unknown)
	for _, f := range old.Running {
		r.busy = append(r.busy, f.Name)
	}
	if len(old.Unknown) > 0 {
		r.say("!", "can't tell whether the program still runs the old code of %s: %v", list(old.Unknown, r.verbose), old.Why)
	}
	if len(old.Moved) > 0 {
		r.tell(control.Event{Event: "moved", Functions: old.Moved}, "·", "moved %s to the new code", loops(old.Moved, false, r.verbose))
	}
	if len(old.Waiting) > 0 {
		r.tell(control.Event{Event: "waiting_for_loop", Functions: old.Waiting}, "·", "%s goes on in the new code when its loop begins again", list(old.Waiting, r.verbose))
	}
	for _, can := range []bool{false, true} {
		e := control.Event{Event: "still_running"}
		var names []string
		loop := false
		for _, f := range old.Running {
			if f.Can != can {
				continue
			}
			n := list([]string{f.Name}, r.verbose)
			if f.Why != nil {
				n += fmt.Sprintf(" (%v)", f.Why)
				e.Reasons = append(e.Reasons, n)
			}
			names, e.Functions = append(names, n), append(e.Functions, f.Name)
			loop = loop || !errors.As(f.Why, new(*session.Debugger))
		}
		if len(names) == 0 {
			continue
		}
		then := "is called again"
		if can {
			then = "leaves that loop"
		}
		if r.command != "" && loop && !r.hold.on {
			then += ". If it goes on for long, hcc restarts the program"
		}
		r.tell(e, "·", "still running its old code: %s. It gets the new code when it %s", strings.Join(names, ", "), then)
	}
	if len(old.Loops) > 0 {
		why := "it keeps its old code because it doesn't return: " + list(old.Loops, r.verbose)
		if r.hold.on {
			r.hold.loops = true
			r.tell(control.Event{Event: "still_running", Functions: old.Loops, Reasons: []string{why}}, "·", "%s\n%s", r.anew(), why)
			return nil
		}
		r.tell(control.Event{Event: "restarting", Functions: old.Loops, Reasons: []string{why}, Diagnostics: r.standing}, "↻", "a restart is needed\n%s", why)
		r.loop = true
		err := r.again(time.Now())
		r.loop = false
		return err
	}
	return nil
}

// gone reports whether the program ended. If it did just now, that is why there
// is an error.
func (r *runner) gone(err error) bool {
	if err != nil && !r.s.Ended() && !expected(err) {
		select {
		case e := <-r.s.Done:
			r.s.Done <- e
		case <-r.s.Over():
		case <-time.After(300 * time.Millisecond):
		}
	}
	return err != nil && r.s.Ended()
}

func (r *runner) loaded(n uint32) error {
	t0 := time.Now()
	var res *session.Result
	err := session.ErrStale
	coming := r.command != "" && !r.waiting && r.team.holds(r) && (r.early.IsZero() || t0.Sub(r.early) < 4*time.Second)
	for errors.Is(err, session.ErrStale) {
		err = r.during(stamps(r.s.Files()), func(ctx context.Context) (err error) {
			res, err = r.s.Loaded(ctx, n, coming)
			return err
		})
	}
	if errors.Is(err, errStopped) {
		r.wait(func() { r.s.Pass(n) })
		return nil
	} else if r.gone(err) {
		return nil
	}
	if errors.Is(err, session.ErrAhead) {
		if r.early.IsZero() {
			r.early = t0
		}
		c := r.s.Conn
		time.AfterFunc(20*time.Millisecond, func() { c.Later(n) })
		return nil
	}
	r.early = time.Time{}
	defer r.addNew()
	if errors.Is(err, session.ErrWaiting) && len(r.hold.files) > 0 {
		r.s.GiveUp()
		why := "a library was loaded without the latest changes. hcc patch brings them in"
		if why != r.brought {
			r.brought = why
			r.tell(control.Event{Event: "refused", Reasons: []string{why}, Diagnostics: r.standing}, "·", "%s", why)
		}
		return nil
	}
	if errors.Is(err, session.ErrWaiting) {
		r.waiting = true
		r.tell(control.Event{Event: "waiting_for_frame"}, "·", "%v", err)
		return nil
	}
	r.follow(res)
	if r.library(res, err, time.Since(t0)) {
		return r.rebuild(t0)
	}
	r.wait(r.s.Describe)
	r.warn()
	return nil
}

// library says what became of one that the program has just loaded. It reports
// whether that needs a build.
func (r *runner) library(res *session.Result, err error, took time.Duration) bool {
	e := r.outcome(res, err, nil, took)
	why := strings.Join(e.Reasons, "\n")
	bad := mistakes(err)
	if len(bad) > 0 {
		why = "compile error\n" + bad[0].Output
	}
	text := fmt.Sprint(res.Libraries, res.Patched, res.Without, res.Late, res.Kept, err)
	if len(res.Patched)+len(res.Without)+len(res.Kept) == 0 && err == nil || text == r.brought { // some programs load a library over and over
		return false
	}
	r.brought = text
	defer r.fills(res)
	defer r.keeps(res)
	lacks := "a library was loaded without the latest changes"
	if res.Ahead {
		lacks = "a library was loaded with changes that the program lacks"
	}
	if errors.As(err, new(*link.Restart)) {
		r.unfit = r.s.Conn.PID
		doubt := "It may not fit the program: don't rely on what that does until it has started again"
		e.Reasons, why = append(e.Reasons, doubt), why+"\n"+doubt
	}
	if len(res.Patched) > 0 {
		late := ""
		if res.Late {
			late = ". Until now, it ran its old code"
		}
		r.tell(r.outcome(res, nil, nil, took), "✓", "patched %s · %dms · in %s, loaded just now%s", list(res.Patched, r.verbose), took.Milliseconds(), strings.Join(res.Libraries, ", "), late)
	}
	var behind *session.Behind
	switch {
	case err == nil:
	case errors.As(err, &behind):
		then := ", which hcc is compiling. The program waits for them, 5 s at most"
		if r.building {
			then = ""
		} else if r.pid != 0 {
			then = ", which hcc is compiling"
		}
		r.say("·", "%s was loaded without the latest changes%s", strings.Join(behind.Libraries, ", "), then)
	case len(bad) > 0, r.pid != 0, errors.As(err, new(*session.Debugger)):
		r.tell(e, "✗", "%s\n%s", lacks, why)
	case r.command != "" && !r.hold.on:
		e.Event = "restarting"
		r.tell(e, "↻", "%s, and a restart is needed\n%s", lacks, why)
		return true
	default:
		r.tell(e, "↻", "%s: build it, and start the program again\n%s", lacks, why)
	}
	if len(res.Without) > 0 {
		r.say("·", "%s was loaded without the changes that didn't get into the program", strings.Join(res.Without, ", "))
	}
	return false
}

// settle waits until the editor has finished writing. Many empty the file
// first, and the text can take a while to follow.
func (r *runner) settle(now map[string]string, changed map[string]bool) (map[string]string, map[string]bool) {
	for t0 := time.Now(); ; {
		time.Sleep(10 * time.Millisecond)
		again := stamps(r.s.Files())
		if len(diff(now, again)) == 0 && (!emptied(changed, again) || time.Since(t0) > time.Second) || r.signalled() {
			r.s.Note(changed)
			return now, changed
		}
		now = again
		changed = r.changes(now)
	}
}

// changes returns what was saved since r.seen, and the headers that were
// deleted.
func (r *runner) changes(now map[string]string) map[string]bool {
	out := diff(r.seen, now)
	for _, f := range r.s.Removed() {
		if st, ok := now[f]; ok && st == "" {
			out[f] = true
		}
	}
	return out
}

// lastSave returns when the last of some files was saved: after a time at least.
func lastSave(files []string, after time.Time) time.Time {
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(after) && fi.ModTime().Before(time.Now()) {
			after = fi.ModTime()
		}
	}
	return after
}

// addNew starts to watch headers that weren't used before.
func (r *runner) addNew() {
	r.quiet = 0
	for f, st := range stamps(r.s.Files()) {
		if _, ok := r.seen[f]; !ok {
			if r.s.Outdated(f) {
				st = "" // it was saved again since its compile
			}
			r.seen[f] = st
		}
	}
	r.team.watching(r, r.s.Files())
}

// used is r.seen without the files that don't matter anymore.
func (r *runner) used() map[string]string {
	out := map[string]string{}
	for _, f := range r.s.Files() {
		if st, ok := r.seen[f]; ok {
			out[f] = st
		}
	}
	return out
}

// rebuild builds the program and starts it again. The old one runs until the
// new one is ready, and goes on if the build fails. saved is when the save
// was first seen.
func (r *runner) rebuild(saved time.Time) error {
	if r.first != nil {
		return r.askFirst()
	}
	defer r.trying()()
	defer func() { r.tried = time.Now() }()
	r.building, r.quiet = true, 0
	r.team.away(r)
	defer func() {
		r.building = false
		r.unlock()
		r.team.back(r)
	}()
	defer r.s.Built()
	var before []string
	if r.refusal != nil {
		before = r.refusal.late
	}
	var built, read time.Duration
	var compiled int
	var texts [][sha256.Size]byte // of those
	var doubted map[string]bool
	var coming map[string]string // the files of the new program
	var began time.Time
	inEach := 0 // builds that failed while the same files were saved
	r.s.Discard(r.s.Lacking())
	again := false
	asked, since := saved, time.Time{}
	for ; ; asked = time.Now() {
		m, mine := r.team.share(r, asked, since)
		how := loud
		if !mine {
			how = silent
		}
		r.quietly(how, func() { r.tell(control.Event{Event: "building"}, "›", "building: %s", r.command) })
		t := time.Now()
		seen := r.used()
		r.stuck = nil
		out, err := m.run(r, mine)
		if errors.Is(err, errAbandoned) {
			continue
		} else if errors.As(err, &ended{}) {
			return err
		}
		built = time.Since(t)
		t = time.Now()
		var theirs []string // saved during a build that failed
		if err != nil && r.team != nil {
			r.stuck = &stuck{m, r.team.others(r)}
			theirs = session.SavedSince(slices.Collect(maps.Keys(r.stuck.files)), m.began)
		}
		for f, st := range stamps(slices.Collect(maps.Keys(seen))) {
			if st != seen[f] && (slices.Contains(before, f) || r.s.Generated(f)) {
				seen[f] = st
			}
		}
		if err == nil {
			err = r.during(seen, func(ctx context.Context) (err error) {
				compiled, err = r.read(ctx)
				return err
			})
			out = ""
		} else if strings.TrimSpace(out) == "" && errors.As(err, new(*exec.ExitError)) {
			out = "it printed nothing: " + r.command
		}
		r.noticed = time.Time{}
		read = time.Since(t)
		if errors.Is(err, errStopped) && r.signalled() {
			return nil
		}
		var old *session.Outdated
		// What was saved meanwhile may be in the build or not.
		now := fresh(r.s.Files())
		changed := diff(r.seen, now)
		if len(changed) > 0 {
			r.seen, changed = r.settle(now, changed)
		}
		late := slices.DeleteFunc(slices.Sorted(maps.Keys(changed)), r.s.Generated)
		late = append(late, theirs...)
		known := len(late) > 0
		began, coming = m.began, stamps(r.s.Coming())
		for _, f := range r.s.ComingSince(began) {
			if _, ok := seen[f]; !ok && !changed[f] {
				changed[f], late = true, append(late, f)
			}
		}
		if len(late) > 0 {
			repeated := within(late, before)
			if !repeated || err != nil {
				if errors.As(err, &old) {
					r.s.Discard(old.Files)
				}
				r.s.Discard(slices.Concat(late, r.team.overtook(r)))
				r.discardMissing()
			}
			if !repeated {
				inEach = 0
			}
			if !repeated || err != nil && (!again || inEach < 5 && !slices.Equal(texts, textsOf(before))) {
				inEach++
				r.say("·", "a file was saved during the build")
				if known && r.putOff(late) {
					return nil
				}
				r.loop, since, before, texts, again = false, time.Now(), late, textsOf(late), again || repeated
				saved = lastSave(late, saved)
				continue
			}
			if !errors.Is(err, session.ErrStale) {
				rewritten(r.say, late)
				doubted = changed
			}
		}
		if errors.Is(err, session.ErrStale) {
			continue
		}
		if errors.As(err, &ended{}) {
			return err
		}
		if err != nil {
			if err := r.ending(); err != nil {
				return err
			}
		}
		if errors.Is(err, errStopped) {
			continue // the program crashed
		}
		switch {
		case errors.As(err, &old) && !again:
			again = true
			r.s.Discard(old.Files)
			r.discardMissing()
			since = time.Now()
			continue
		case errors.As(err, &old):
			return r.failed(control.Event{Event: "error"}, "the build command ended well but didn't bring %s up to date: %s is newer; %s", old.Program, old.Files[0], r.still())
		case err != nil && out != "":
			e := control.Event{Event: "error", Diagnostics: control.Diagnose(out, cmp.Or(r.base, "."), cmp.Or(r.from, folder(r.db)))}
			if len(e.Errors) > 0 {
				e.Event = "compile_error"
			}
			return r.failed(e, "the build failed (%v); %s\n%s", err, r.still(), out)
		case err != nil:
			e := r.outcome(nil, err, nil, 0)
			if e.Event == "refused" {
				e.Event = "error"
			}
			return r.failed(e, "%v; %s", err, r.still())
		}
		break
	}

	if r.returned() {
		return nil
	}
	r.doubted = doubted
	r.s.Doubt(doubted, coming, began)
	for f, st := range coming {
		if _, ok := r.seen[f]; !ok {
			r.seen[f] = st
		}
	}
	stopped := time.Now()
	if err := r.replace(saved); err != nil || !r.alive {
		return err
	}
	if r.verbose {
		r.say("·", "build %v, read the new build %v (%d files compiled again), stop and start %v", built.Round(time.Millisecond), read.Round(time.Millisecond), compiled, time.Since(stopped).Round(time.Millisecond))
	}
	return nil
}

// stop ends the running program to make room for the next one. It fails if
// the program ended by itself and the run is over.
func (r *runner) stop() error {
	if !r.started {
		return nil
	}
	select {
	case err := <-r.s.Done:
		if r.team == nil || r.ordered {
			return r.over(err)
		}
		r.life = life{} // most likely because another one was stopped
		return nil
	default:
	}
	if err := r.end(syscall.SIGTERM); r.ordered {
		return r.over(err)
	}
	return nil
}

// obey passes on a signal that ends the run, once the program has ended.
func (r *runner) obey(sig os.Signal) {
	r.ordered = true
	r.drop()
	r.order(sig)
}

// order tells the program to end, or kills it if it was told before.
func (r *runner) order(sig os.Signal) {
	if r.kill != nil {
		sig = os.Kill
	}
	r.s.Signal(sig)
	r.kill = time.After(patience)
}

// overdue is for a program that was told to end and still runs.
func (r *runner) overdue() {
	if r.s.Debugged() {
		if !r.held {
			r.say("·", "a debugger holds the program, which can't end until it is let go")
		}
		r.held, r.kill = true, time.After(time.Second)
		return
	}
	if r.held { // it can only end from now on
		r.held, r.kill = false, time.After(patience)
		return
	}
	if !r.killed {
		r.say("·", "the program didn't end within %v, so it was killed", patience)
	}
	r.s.Signal(syscall.SIGKILL)
	r.killed, r.kill = true, time.After(100*time.Millisecond) // a script may have started another one meanwhile
}

// end asks the program to end, or makes it: at once if a signal asks for that.
func (r *runner) end(sig os.Signal) (err error) {
	r.s.Ending()
	if len(r.crashes) > 0 {
		r.s.Drop(r.crashes[0]) // it listens to nothing else
		r.crashes = nil
	}
	if r.kill == nil {
		r.order(sig)
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err = <-r.s.Done:
			r.life = life{}
			return err
		case <-tick.C:
			r.wait(r.s.LetEnd)
		case n := <-r.loads():
			r.wait(func() { r.s.Pass(n) })
		case c := <-r.control.Asks():
			c.Answer(r.status(c.Request, r.facts()))
		case sig := <-r.term:
			r.obey(sig)
		case <-r.kill:
			r.overdue()
		}
	}
}

// build runs the build command and returns its output, or shows it if live is
// true. The program goes on meanwhile. If it ends by itself, or a signal asks
// hotcraft to end, so does the build.
func (r *runner) build(live bool) (string, error) {
	if err := r.lock(syscall.LOCK_EX, live); err != nil {
		return "", err
	}
	if old := r.team.overtook(r); len(old) > 0 {
		r.s.Discard(old)
	}
	cmd := exec.Command("sh", "-c", r.command)
	if r.locked != nil {
		// If hcc is killed, the outer shell keeps the lock until the build ends. What that leaves behind doesn't.
		cmd = exec.Command("sh", "-c", `sh -c "$1" 3>&-; exit $?`, "sh", r.command)
		cmd.ExtraFiles = []*os.File{r.locked}
	}
	cmd.Dir = r.base
	var out bytes.Buffer
	if live {
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	} else {
		cmd.Stdout, cmd.Stderr = &out, &out
	}
	if !live || r.tty == nil {
		child.Alone(cmd) // Ctrl-C is for the program, which may not even end then
	}
	if r.rec != nil {
		env, err := r.rec.Begin()
		if err != nil {
			return "", err
		}
		cmd.Env = env
		defer func() {
			if err := r.rec.End(); err != nil {
				r.say("✗", "the commands of the build couldn't be recorded: %v", err)
			}
		}()
	}
	var err error
	ctx, end := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = child.Run(ctx, cmd)
	}()
	defer end()
	if err := r.until(done, live, func() { end(); <-done }); err != nil {
		return "", err
	}
	r.reading()
	if err != nil && !r.started && r.signalled() {
		return "", r.stopped() // Ctrl-C reaches both
	}
	return tail(out.String(), 100), err
}

// until handles everything but saves until something is done. If the run is
// over before, it cancels that and returns why.
func (r *runner) until(done <-chan struct{}, live bool, cancel func()) error {
	defer func(was bool) { r.building = was }(r.building)
	r.building = true
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if r.ordered {
				cancel()
				return errStopped
			}
			if r.alive && r.hopeless == nil {
				r.crashed()
			}
		case <-done:
			return nil
		case err := <-r.done():
			if err := r.over(err); err != nil {
				cancel()
				return err
			}
		case n := <-r.loads():
			r.wait(func() { r.s.Pass(n) })
		case sig := <-r.term:
			cancel()
			if !r.started {
				return ended{128 + int(sig.(syscall.Signal))}
			}
			if len(r.crashes) > 0 {
				return r.leave(sig.(syscall.Signal))
			}
			r.obey(sig)
			return errStopped
		case <-r.intr:
			if !r.started {
				cancel()
				return ended{128 + int(syscall.SIGINT)}
			}
			if len(r.crashes) > 0 {
				cancel()
				return r.leave(syscall.SIGINT)
			}
		case <-r.quit:
			if live {
				cancel()
				return ended{128 + int(syscall.SIGQUIT)}
			}
			r.quitAt = time.Now()
		case c := <-r.control.Calls():
			if err := r.answer(c); err != nil {
				cancel()
				return err
			}
		}
	}
}

// tail returns the last lines of a text.
func tail(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if skip := len(lines) - n; skip > 0 {
		lines = append([]string{fmt.Sprintf("(%d lines before)", skip)}, lines[skip:]...)
	}
	return strings.Join(lines, "\n")
}

// expected reports whether a save failed for a reason that is in the source.
func expected(err error) bool {
	var re *link.Restart
	var ce *session.CompileError
	var de *session.Debugger
	return errors.As(err, &re) || errors.As(err, &ce) || errors.As(err, &de) || errors.As(err, new(*heldBack))
}
