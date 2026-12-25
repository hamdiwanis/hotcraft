package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// without is what a runner knows about processes that run its program without
// the patches.
type without struct {
	looked time.Time    // for such processes
	seen   []int        // then
	told   map[int]bool // since the program started
}

func (w *without) tell(pid int) {
	if w.told == nil {
		w.told = map[int]bool{}
	}
	w.told[pid] = true
}

// unpatched names other instances of the program that don't have its patches,
// such as one that was started by hand.
func (r *runner) unpatched() {
	w := &r.without
	if !r.alive || time.Since(w.looked) < 2*time.Second || !r.team.speaks(r) {
		return
	}
	pids := r.s.Unpatched()
	var lasting []string // others may be about to connect, or to run something else
	for _, pid := range pids {
		if slices.Contains(w.seen, pid) && !w.told[pid] {
			w.tell(pid)
			lasting = append(lasting, fmt.Sprint(pid))
		}
	}
	w.looked, w.seen = time.Now(), pids
	text := "pid %s runs %s too, but doesn't have the patches. Build it and start it again"
	if len(lasting) > 1 {
		text = "pid %s run %s too, but don't have the patches. Build it and start them again"
	}
	if len(lasting) > 0 {
		r.say("!", text, strings.Join(lasting, ", "), filepath.Base(r.exe))
	}
}
