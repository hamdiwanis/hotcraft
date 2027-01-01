package main

import (
	"cmp"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// after is what hcc looks at some time after a patch: whether it had an effect.
type after struct {
	check time.Time // when to look
	busy  []string  // functions that still ran their old code
	idle  []string  // functions that hcc said didn't run
}

// follow begins to look after a patch.
func (a *after) follow(res *session.Result) {
	a.check = time.Now().Add(time.Second)
	if res == nil {
		return
	}
	again := func(n string) bool { return slices.Contains(res.Patched, n) }
	a.busy, a.idle = slices.DeleteFunc(a.busy, again), slices.DeleteFunc(a.idle, again)
}

// followUp tells what it finds then: which functions didn't run at all, and
// later that they have.
func (r *runner) followUp() {
	if time.Now().Before(r.check) || r.s.Ended() || r.s.Debugged() || r.s.Stopped() {
		return
	}
	r.check = time.Now().Add(time.Second)
	r.wait(r.oldData)
	r.idle = slices.DeleteFunc(r.idle, func(n string) bool { // it isn't patched any more
		return !slices.ContainsFunc(r.s.Patched(), func(f session.Function) bool { return f.Name == n })
	})
	if !slices.ContainsFunc(r.s.Patched(), func(f session.Function) bool { return f.Unrun }) {
		return
	}
	var unrun []string
	known := false
	if r.wait(func() { unrun, known = r.s.Unrun() }); !known {
		r.check = time.Now()
		return
	}
	in := func(list []string) func(string) bool {
		return func(n string) bool { return slices.Contains(list, n) }
	}
	if fresh := slices.DeleteFunc(slices.Clone(unrun), in(slices.Concat(r.busy, r.idle))); len(fresh) > 0 {
		r.idle = append(r.idle, fresh...)
		r.tell(control.Event{Event: "not_run", Functions: fresh}, "·", "not run since the patch: %s. If it only runs at startup, %s", list(fresh, r.verbose), r.anew())
	} else if len(r.idle) > 0 && !slices.ContainsFunc(r.idle, in(unrun)) {
		r.tell(control.Event{Event: "now_ran", Functions: r.idle}, "·", "now it ran: %s", list(r.idle, r.verbose))
		r.idle = nil
	}
}

// anew says how to start the program with what was saved.
func (r *runner) anew() string { return r.needed("") }

func (r *runner) needed(before string) string {
	return "a restart is needed: " + before + r.howToRestart()
}

func (r *runner) howToRestart() string {
	tty := r.tty
	if r.first != nil {
		tty = r.first.tty
	}
	switch {
	case r.pid != 0:
		return "build and start the program again"
	case tty == nil:
		return "type hcc restart"
	}
	return `press Ctrl-\ or type hcc restart`
}

// advice says how a refused change can go live.
func (r *runner) advice(re *link.Restart) string {
	if re.Futile() {
		return "and a restart doesn't help. The change goes live once this is solved:"
	}
	if first := cmp.Or(r.first, r); first.command == "" && first.pid == 0 && (first.several() || r.s != nil && r.s.Unbuilt()) {
		return r.needed("build the program, then ") // or it starts the old one
	}
	return r.anew()
}

// oldData says which functions go on using a constant that a patch replaced.
func (r *runner) oldData() {
	uses, _ := r.s.StillUsing()
	for _, ends := range []bool{true, false} {
		var who, what []string
		for _, u := range uses {
			if u.Ends != ends {
				continue
			}
			if what = append(what, u.What); u.Func != "" {
				who = append(who, u.Func)
			}
		}
		if len(what) == 0 {
			continue
		}
		slices.Sort(who)
		slices.Sort(what)
		who, what = slices.Compact(who), slices.Compact(what)
		by, until := "", "Only a restart changes that"
		if len(who) > 0 {
			by = ": " + list(who, r.verbose)
		}
		if ends {
			until = "It gets the new data when it is called again"
		}
		r.tell(control.Event{Event: "still_using", Functions: who}, "·", "still using the old %s%s. %s", list(what, r.verbose), by, until)
	}
}
