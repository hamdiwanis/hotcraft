package main

import (
	"crypto/sha256"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/watch"
)

// hold keeps saves back until the user asks for them.
type hold struct {
	on    bool
	now   bool            // the user asked
	files []string        // that wait
	texts map[string]text // of the files as they were last handled
	frame map[string]bool // files of the patch that waits for hotcraft_frame()
	calls []*control.Call // that wait for the end of a build
	loops bool            // old code that doesn't return would need a restart
}

// outcome is what a save led to, and what came after that.
type outcome struct {
	control.Event
	Then   []control.Event `json:"then,omitempty"`
	Others []outcome       `json:"others,omitempty"` // of the programs that run with this one
}

var outcomes = append([]string{"patched", "unchanged", "watching", "waiting_for_frame"}, failures...)

type text struct {
	stamp string
	sum   [sha256.Size]byte
}

// failures are the outcomes that leave the program without what was saved.
var failures = []string{"compile_error", "error", "refused", "crashed"}

// collect returns what to patch with: nothing while hcc is paused.
func (r *runner) collect(now map[string]string, changed map[string]bool) map[string]bool {
	h := &r.hold
	if !h.on || h.now {
		return changed
	}
	r.remember(now)
	if len(changed) > 0 {
		now, changed = r.settle(now, changed)
	}
	for f := range changed {
		if sum, same := r.asBefore(f); same {
			r.seen[f], h.texts[f] = now[f], text{now[f], sum}
			delete(changed, f)
		}
	}
	if len(changed) > 0 && r.waiting {
		r.s.GiveUp()
		r.waiting = false
		maps.Copy(changed, h.frame)
		r.undone(h.frame)
	}
	saved := slices.Sorted(maps.Keys(changed))
	if slices.Equal(saved, h.files) {
		return nil
	}
	e := control.Event{Event: "saved", Files: saved}
	if len(saved) > 0 {
		e.Mark, e.Message = "·", "waiting for hcc patch: "+files(saved, 0, false)
	}
	if len(h.files) == 0 {
		r.write(e.Mark, e.Message)
	}
	h.files = saved
	r.control.Emit(e)
	return nil
}

// asBefore reports whether a file has the text in it that was last handled.
func (r *runner) asBefore(file string) (sum [sha256.Size]byte, same bool) {
	t := r.hold.texts[file]
	sum, err := sumOf(file)
	return sum, err == nil && t.stamp == r.seen[file] && t.sum == sum
}

// kept returns the files that wait for hcc patch now. It is for while hcc is at
// work, and changes nothing.
func (r *runner) kept() []string {
	h := &r.hold
	if !h.on {
		return h.files
	}
	now := stamps(slices.Collect(maps.Keys(r.seen)))
	changed := diff(r.seen, now)
	maps.DeleteFunc(changed, func(f string, _ bool) bool { return now[f] == watch.Gone })
	for _, f := range h.files {
		changed[f] = true
	}
	maps.DeleteFunc(changed, func(f string, _ bool) bool {
		_, same := r.asBefore(f)
		return same
	})
	if len(changed) > 0 && r.waiting {
		maps.Copy(changed, h.frame)
	}
	return slices.Sorted(maps.Keys(changed))
}

// remember keeps the texts of files that are still as they were handled.
func (r *runner) remember(now map[string]string) {
	sums := map[string]text{}
	for f, stamp := range r.seen {
		if stamp == "" || stamp != now[f] || stamp == r.hold.texts[f].stamp {
			continue
		}
		if sum, err := sumOf(f); err == nil {
			sums[f] = text{stamp, sum}
		}
	}
	for f, stamp := range fresh(slices.Collect(maps.Keys(sums))) {
		if t := sums[f]; t.stamp == stamp {
			r.hold.texts[f] = t
		}
	}
}

func sumOf(file string) (sum [sha256.Size]byte, err error) {
	b, err := os.ReadFile(file)
	return sha256.Sum256(b), err
}

func (r *runner) unsaved() (now map[string]string, changed map[string]bool) {
	now = r.state(fresh)
	return now, diff(r.seen, now)
}

// catchUp handles all that was saved, also while hcc is paused.
func (r *runner) catchUp() error {
	r.hold.now = true
	defer func() {
		if r.hold.now = false; r.hold.on {
			r.recall()
		}
	}()
	if r.alive && len(r.crashes) == 0 {
		r.crashed()
	}
	if r.alive {
		for _, f := range r.s.Arrived(true) {
			r.seen[f] = ""
		}
	}
	for len(r.quit) == 0 && !r.signalled() {
		if _, changed := r.unsaved(); len(changed) == 0 && !r.loose() {
			break
		}
		r.quiet = 0
		if err := r.look(); err != nil {
			return err
		}
		if r.alive && (r.hopeless != nil || r.s.Ended()) {
			if err := r.ending(); err != nil {
				return err
			}
		}
		if !r.alive {
			break
		}
	}
	return nil
}

// saves carries out the requests about when to patch.
func (r *runner) saves(cmd string) (any, error) {
	h := &r.hold
	before := r.result.Time
	switch cmd {
	case "pause":
		if h.on {
			r.collect(r.unsaved())
		} else {
			r.pause()
		}
		return r.paused(), nil
	case "resume":
		e := control.Event{Event: "resumed", Mark: "·", Message: "every save is patched again"}.Stamp()
		if h.on {
			if h.loops {
				r.s.Retry()
			}
			r.quiet = 0
			*h = hold{calls: h.calls}
			r.team.write(r, e.Mark, e.Message)
			r.control.Emit(e)
		}
		return e, nil
	case "result":
		if h.on {
			if r.collect(r.unsaved()); len(h.files) > 0 {
				return r.paused(), nil
			}
			return r.result, nil
		}
		if err := r.catchUp(); err != nil {
			return nil, fatal{err}
		}
		if r.doomed() && r.result.Time == before {
			return nil, errEnding
		}
		return r.result, nil
	}
	r.recall()
	err := r.catchUp()
	if err == nil && !r.started && r.result.Time == before {
		err = r.again(time.Now())
	}
	if err != nil {
		return nil, fatal{err}
	}
	if r.doomed() && r.result.Time == before {
		return nil, errEnding
	}
	if h.on && r.result.Time == before && !r.waiting && !slices.Contains(failures, r.result.Event.Event) {
		return control.Event{Event: "unchanged", Mark: "·", Message: "nothing new since the last patch"}.Stamp(), nil
	}
	return r.result, nil
}

func (r *runner) pause() {
	r.hold.on, r.hold.texts = true, map[string]text{}
	r.recall()
	r.noticed = time.Time{}
	e := r.paused()
	r.team.write(r, e.Mark, e.Message)
	r.control.Emit(e)
	r.collect(r.unsaved())
}

func (r *runner) paused() control.Event {
	e := control.Event{Event: "paused", Mark: "·", Files: r.hold.files, Message: "paused: saves wait for hcc patch, or for hcc resume"}
	if len(e.Files) > 0 {
		e.Message = pausedWith(len(e.Files))
	}
	return e.Stamp()
}

func pausedWith(changed int) string {
	if changed == 0 {
		return "paused, nothing changed"
	}
	return "paused, " + count(changed, "file") + " changed"
}

// whatNext names what makes hcc try again: a save, in the words of the caller,
// or an order.
func whatNext(paused bool, save string) string {
	if paused {
		return "hcc patch"
	}
	return save
}

func (r *runner) waits(c *control.Call) bool {
	return r.building && slices.Contains([]string{"patch", "pause", "resume", "result"}, c.Cmd)
}

// postpone keeps a request for after the build, and reports whether it did.
func (r *runner) postpone(c *control.Call) bool {
	if !r.waits(c) {
		return false
	}
	r.hold.calls = append(r.hold.calls, c)
	return true
}

// aside does short work during a build. Requests that come meanwhile don't wait for the
// end of the build, but for those that postpone keeps.
func (r *runner) aside(work func()) error {
	n := len(r.hold.calls)
	work()
	for {
		i := slices.IndexFunc(r.hold.calls[min(n, len(r.hold.calls)):], func(c *control.Call) bool { return !r.waits(c) })
		if i < 0 {
			return nil
		}
		c := r.hold.calls[n+i]
		r.hold.calls = slices.Delete(slices.Clone(r.hold.calls), n+i, n+i+1)
		if err := r.answer(c); err != nil {
			return err
		}
	}
}

func (r *runner) postponed() error {
	for len(r.hold.calls) > 0 {
		c := r.hold.calls[0]
		r.hold.calls = r.hold.calls[1:]
		if err := r.answer(c); err != nil {
			return err
		}
	}
	return nil
}
