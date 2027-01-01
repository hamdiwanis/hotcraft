package main

import (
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
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
	"github.com/hamdiwanis/hotcraft/internal/watch"
)

// meanwhile decides about files that were saved during a build: it may have
// them or not.
type meanwhile struct {
	files []string            // of the last build
	texts [][sha256.Size]byte // that they had after it
	tries int                 // builds in a row that failed while these were saved
	older []string            // files that a build was run once more for, as the program was older
}

// verdict is what comes after a build.
type verdict int

const (
	enough    verdict = iota
	takeSaves         // it has to run once more, for what was saved
	takeOlder         // and for what it didn't notice
	readAgain         // and because files changed after it, while hcc read the program
)

// next decides that. late was saved during the build. The program can't be used if
// there is an error.
func (m *meanwhile) next(late []string, err error, failed bool) verdict {
	old := outdated(err)
	was := m.older
	m.older = append(m.older[:len(m.older):len(m.older)], old...)
	switch {
	case len(late) > 0 && m.again(late, failed):
		return takeSaves
	case errors.Is(err, session.ErrStale):
		return readAgain
	case !within(old, was):
		return takeOlder
	}
	return enough
}

// outdated returns the files that are newer than the program, if that is the error.
func outdated(err error) []string {
	if old := new(session.Outdated); errors.As(err, &old) {
		return old.Files
	}
	return nil
}

// again reports whether the build has to run once more. If the same files change
// each time, the build writes them itself, most likely.
func (m *meanwhile) again(late []string, failed bool) bool {
	texts := textsOf(late)
	switch {
	case !within(late, m.files):
		m.tries = 0
	case !failed || m.tries == 5 || slices.Equal(texts, m.texts):
		return false
	}
	m.files, m.texts, m.tries = late, texts, m.tries+1
	return true
}

func textsOf(files []string) (sums [][sha256.Size]byte) {
	for _, f := range files {
		sum, _ := sumOf(f)
		sums = append(sums, sum)
	}
	return sums
}

// within reports whether all of the files are among others.
func within(late, others []string) bool {
	return !slices.ContainsFunc(late, func(f string) bool { return !slices.Contains(others, f) })
}

// rewritten says that a build after a build changed the same files.
func rewritten(say func(mark, format string, args ...any), late []string) {
	change := "changes"
	if len(late) > 1 {
		change = "change"
	}
	say("!", "%s %s during every build, so the program may lack what you just saved there", files(late, 0, false), change)
}

// ready gets everything done that comes before the programs start. One build
// is for all of them.
func ready(rs ...*runner) error {
	rs[0].keep()
	var m meanwhile
	var left []string
	var began time.Time
	for {
		late, err := first(rs)
		if began.IsZero() {
			began = rs[0].began
		}
		var old *session.Outdated
		if err != nil && (rs[0].command == "" || !errors.As(err, &old)) {
			drop(rs)
			return err
		}
		next := m.next(late, err, err != nil && !afterLink(old))
		if next == enough && err != nil {
			drop(rs)
			return hopeless(old, late)
		} else if next == enough {
			if len(late) > 0 {
				rewritten(say, late)
			}
			for _, r := range rs {
				r.doubted = setOf(late)
				r.owed, r.writes = maps.Clone(r.doubted), maps.Clone(r.doubted)
			}
			break
		}
		if next == takeSaves {
			say("·", "a file was saved during the build")
		} else {
			say("·", "%s", unnoticed(err))
		}
		for _, r := range rs {
			left = append(left, r.discard(slices.Concat(late, outdated(err)))...)
		}
		drop(rs)
	}
	for _, r := range rs {
		r.s.Doubt(r.doubted, except(stamps(r.s.Files()), left), began, nil)
		r.equip()
	}
	return nil
}

func drop(rs []*runner) {
	for _, r := range rs {
		if r.s != nil {
			r.s.Close()
		}
		r.s, r.began = nil, time.Time{}
	}
}

// afterLink reports whether a file changed after the program was there: the build
// did that itself, most likely.
func afterLink(old *session.Outdated) bool {
	fi, err := os.Stat(old.Program)
	return err == nil && slices.ContainsFunc(old.Files, func(f string) bool { return changedAfter(f, fi.ModTime()) })
}

// hopeless says why there is no program to start.
func hopeless(old *session.Outdated, late []string) error {
	if slices.Contains(late, old.Files[0]) {
		return fmt.Errorf("%s. If you saved it yourself, start hcc again", tooLate(old.Files[0], old.Program))
	}
	return fmt.Errorf("%s. Make a clean build", notBuilt(old))
}

func unnoticed(err error) string {
	return fmt.Sprintf("the build didn't notice that %s changed, so hcc deletes what it made of that", filepath.Base(outdated(err)[0]))
}

func notBuilt(old *session.Outdated) string {
	return fmt.Sprintf("the build command ended well but didn't bring %s up to date: %s is newer", old.Program, old.Files[0])
}

// first runs the first build, and reads it for each program. It returns the files
// that were saved meanwhile. If programs are too old, the error has the files of all.
func first(rs []*runner) (late []string, err error) {
	var all *session.Outdated
	for _, r := range rs {
		if r != rs[0] {
			r.began = rs[0].began
			if rs[0].rec != nil {
				r.db, r.from, r.rec = rs[0].db, rs[0].from, rs[0].rec
			}
		}
		err := r.prepare()
		var old *session.Outdated
		if err != nil && (r.command == "" || !errors.As(err, &old)) {
			return nil, err
		}
		if all == nil {
			all = old
		} else if old != nil {
			all.Files = append(all.Files, old.Files...)
		}
		if r.command != "" {
			late = append(late, r.s.Saved(r.began)...)
		}
	}
	if slices.Sort(late); all != nil {
		err = all
	}
	return slices.Compact(late), err
}

func changedAfter(file string, t time.Time) bool {
	fi, err := os.Stat(file)
	return err == nil && fi.ModTime().After(t)
}

func setOf(files []string) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		out[f] = true
	}
	return out
}

func except(stamps map[string]string, files []string) map[string]string {
	for _, f := range files {
		delete(stamps, f)
	}
	return stamps
}

// tooLate is for a file that the build changes after it has made the program.
func tooLate(file, program string) string {
	return fmt.Sprintf("%s changes during every build, after that has made %s. Have the build write it before, or only when something in it is different", filepath.Base(file), program)
}

// discard has the next build make everything again that it made from these files,
// and returns those for which that isn't sure.
func (r *runner) discard(files []string) []string {
	defer r.discardMissing()
	out, left := r.s.Discard(files)
	discarded.add(out)
	return left
}

// discarded are the object files that a build has to make again. One build is for
// all programs.
var discarded redo

type redo struct {
	mu    sync.Mutex
	files []string
}

func (d *redo) add(files []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.files = append(d.files, files...)
}

// refused reports whether a build that went well has to run once more for them.
func (d *redo) refused() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	files := d.files
	d.files = nil
	return session.Refused(files)
}

// made is a build that has ended.
type made struct {
	began       time.Time
	built, read time.Duration
	out         string // of the command, if that failed
	err         error  // of the command, or of reading what it made
	compiled    int
	late        []string          // files that were saved meanwhile, so it may lack their last text
	runs        bool              // the program that runs is made from some of those
	coming      map[string]string // the files of the new program
}

// unstarted is about the builds since the program was started last. Their object files
// are still there, so the next build may take them.
type unstarted struct {
	began  time.Time      // the first of them
	builds [][2]time.Time // when each began and ended
	left   []string       // files saved meanwhile, that something may still be made from as they were
	lacked []string       // the same for those that the program had an old text of
}

// once runs the build command one time, or waits for a program that does, and
// reads the new program. before are files that the build before changed too. It
// fails if there is nothing more to do here.
func (r *runner) once(asked, since time.Time, before []string) (*made, error) {
	m, mine := r.team.share(r, asked, since)
	how := loud
	if !mine {
		how = silent
	}
	r.quietly(how, func() { r.tell(control.Event{Event: "building"}, "›", "building: %s", r.command) })
	t, seen := time.Now(), r.used()
	r.stuck = nil
	was := maps.Clone(seen)
	out, err := m.run(r, mine)
	earlier := r.unstarted.builds
	r.unstarted.builds = append(earlier[:len(earlier):len(earlier)], [2]time.Time{m.began, time.Now()})
	r.unstarted.began = r.unstarted.builds[0][0]
	if errors.Is(err, errAbandoned) || errors.As(err, &ended{}) {
		return nil, err
	}
	b := &made{began: m.began, built: time.Since(t), out: out, err: err}
	t = time.Now()
	var theirs []string // saved during a build that failed
	if err != nil && r.team != nil {
		r.stuck = &stuck{m, r.team.others(r)}
		theirs = session.SavedSince(slices.Collect(maps.Keys(r.stuck.files)), m.began)
	}
	now := r.state(stamps)
	for f := range diff(seen, now) {
		if slices.Contains(before, f) || r.uncounted[f] || r.s.Generated(f) {
			seen[f] = now[f]
		}
	}
	if err == nil {
		r.s.Suspect(slices.Concat(r.unstarted.left, r.unstarted.lacked))
		b.err = r.during(seen, func(ctx context.Context) (err error) {
			b.compiled, err = r.read(ctx)
			return err
		})
		b.out = ""
	} else if strings.TrimSpace(out) == "" && errors.As(err, new(*exec.ExitError)) {
		b.out = "it printed nothing: " + r.command
	}
	r.noticed = time.Time{}
	b.read = time.Since(t)
	if errors.As(b.err, &ended{}) {
		return nil, b.err
	}
	now = r.state(fresh)
	changed := diff(r.seen, now)
	if len(changed) > 0 {
		r.seen, changed = r.settle(now, changed)
	}
	hidden := maps.Clone(r.seen) // what only a compile finds isn't among the files right after a build
	maps.DeleteFunc(hidden, func(f, _ string) bool { _, ok := now[f]; return ok })
	hidden = fresh(slices.Collect(maps.Keys(hidden)))
	for f := range diff(r.seen, hidden) {
		r.seen[f], changed[f] = hidden[f], true
	}
	b.late = append(slices.DeleteFunc(slices.Sorted(maps.Keys(changed)), r.s.Generated), theirs...)
	if b.err == nil {
		b.late = append(b.late, r.s.Vanished(slices.DeleteFunc(slices.Sorted(maps.Keys(seen)), func(f string) bool {
			return changed[f] || was[f] == watch.Gone || was[f] == ""
		}))...)
	}
	b.runs, b.coming = len(b.late) > 0, stamps(r.s.Coming())
	b.late = append(b.late, r.s.Relisted(b.began)...)
	for _, f := range r.s.ComingSince(b.began) {
		if seen[f] != b.coming[f] && !changed[f] {
			b.late = append(b.late, f)
		}
	}
	if old, unsure := r.s.Unmade(earlier); b.err == nil {
		r.unstarted.left = append(r.unstarted.left, unsure...)
		if len(old) > 0 {
			b.err = &session.Outdated{Files: old, Program: r.exe}
		}
	}
	return b, nil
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
	b, err := r.newest(&saved)
	if b == nil {
		return err
	}
	if r.returned() {
		return nil
	}
	before := &r.unstarted
	for f, st := range b.coming {
		if _, ok := r.seen[f]; !ok {
			r.seen[f] = st
		}
	}
	r.doubted = setOf(b.late)
	compare := setOf(slices.Concat(b.late, before.lacked))
	maps.Copy(compare, r.writes)
	r.s.Doubt(compare, except(b.coming, before.left), before.began, setOf(r.s.Hurried(b.began)))
	stopped, starts := time.Now(), r.starts
	err = r.replace(saved)
	if err == nil && r.starts > starts {
		r.unstarted = unstarted{}
	}
	if err != nil || !r.alive {
		return err
	}
	r.seen = r.used() // what only the compiler finds is new when it has found it
	if r.verbose {
		r.say("·", "build %v, read the new build %v (%d files compiled again), stop and start %v", b.built.Round(time.Millisecond), b.read.Round(time.Millisecond), b.compiled, time.Since(stopped).Round(time.Millisecond))
	}
	r.recipesBuilt()
	return nil
}

// newest builds until a build has everything that was saved, and returns that, or
// nil if there is none to start. The time of the last save goes to last.
func (r *runner) newest(last *time.Time) (*made, error) {
	var m meanwhile
	if r.refusal != nil {
		m.files = r.refusal.late
	}
	var since time.Time
	before := &r.unstarted
	before.lacked = append(before.lacked, r.discard(r.s.Lacking())...)
	for asked := *last; ; asked = time.Now() {
		b, err := r.once(asked, since, m.files)
		if errors.Is(err, errAbandoned) {
			continue
		} else if errors.Is(err, errStopped) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		if errors.Is(b.err, errStopped) && r.signalled() { // the next build has to know what was saved during this one
			before.left = append(before.left, r.discard(b.late)...)
			return nil, nil
		}
		next := m.next(b.late, b.err, b.err != nil)
		if next == takeSaves || next == takeOlder || len(b.late) > 0 && b.err != nil {
			before.left = append(before.left, r.discard(slices.Concat(outdated(b.err), b.late, r.team.overtook(r)))...)
		}
		switch {
		case next == takeSaves:
			r.say("·", "a file was saved during the build")
			if b.runs && r.putOff(b.late) {
				return nil, nil
			}
			r.loop, since, *last = false, time.Now(), lastSave(b.late, *last)
			continue
		case next == readAgain:
			continue
		case len(b.late) > 0:
			rewritten(r.say, b.late)
		}
		if b.err != nil {
			if err := r.ending(); err != nil {
				return nil, err
			}
		}
		if errors.Is(b.err, errStopped) {
			continue // the program crashed
		}
		if next == takeOlder {
			r.say("·", "%s", unnoticed(b.err))
			since = time.Now()
			continue
		}
		if b.err != nil {
			return nil, r.unbuildable(b)
		}
		return b, nil
	}
}

// unbuildable says why there is no new program.
func (r *runner) unbuildable(b *made) error {
	var old *session.Outdated
	switch {
	case errors.As(b.err, &old) && slices.Contains(b.late, old.Files[0]):
		return r.failed(control.Event{Event: "error"}, "%s; %s", tooLate(old.Files[0], old.Program), r.still())
	case errors.As(b.err, &old):
		return r.failed(control.Event{Event: "error"}, "%s; %s", notBuilt(old), r.still())
	case b.out != "":
		e := control.Event{Event: "error", Diagnostics: control.Diagnose(b.out, cmp.Or(r.base, "."), cmp.Or(r.from, folder(r.db)))}
		if len(e.Errors) > 0 {
			e.Event = "compile_error"
		}
		return r.failed(e, "the build failed (%v); %s\n%s", b.err, r.still(), b.out)
	}
	e := r.outcome(nil, b.err, nil, 0)
	if e.Event == "refused" {
		e.Event = "error"
	}
	return r.failed(e, "%v; %s", b.err, r.still())
}

// recipe returns a file that says how to build, if it was saved after the last build:
// it may have the options that a mistake in one of the changed files comes from.
func (r *runner) recipe(changed map[string]bool) string {
	base, err := filepath.Abs(r.base)
	built, there := os.Stat(r.exe)
	if r.command == "" || err != nil || there != nil {
		return ""
	}
	for f := range changed {
		for dir := filepath.Dir(f); dir == base || strings.HasPrefix(dir, base+"/"); dir = filepath.Dir(dir) {
			for _, name := range []string{"CMakeLists.txt", "Makefile", "makefile", "GNUmakefile", "meson.build"} {
				if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.ModTime().After(built.ModTime()) && fi.ModTime().After(r.tried) {
					return name
				}
			}
		}
	}
	return ""
}
