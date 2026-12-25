package main

import (
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// after is what hcc looks at some time after a patch: whether it had an effect.
type after struct {
	check time.Time // when to look
}

func (a *after) follow() { a.check = time.Now().Add(time.Second) }

// followUp tells what it finds then.
func (r *runner) followUp() {
	if time.Now().Before(r.check) || len(r.s.Done) > 0 || r.s.Stopped() {
		return
	}
	r.check = time.Now().Add(time.Second)
	r.wait(r.oldData)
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
