package main

import (
	"fmt"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// also says how many forks of the program were patched with it.
func also(r *session.Result) string {
	switch r.Forks {
	case 0:
		return ""
	case 1:
		return " · also in the process it forked"
	}
	return fmt.Sprintf(" · also in %d processes it forked", r.Forks)
}

// behind names the program's processes that didn't get a patch.
func behind(r *session.Result) string {
	pids := map[string][]string{}
	var order, lines []string
	for _, b := range r.Behind {
		if pids[b.Why] == nil {
			order = append(order, b.Why)
		}
		pids[b.Why] = append(pids[b.Why], fmt.Sprint(b.PID))
	}
	for _, why := range order {
		who := "a process that the program started still runs its old code (pid %s): %s"
		if len(pids[why]) > 1 {
			who = "processes that the program started still run their old code (pid %s): %s"
		}
		lines = append(lines, fmt.Sprintf(who, strings.Join(pids[why], ", "), why))
	}
	return strings.Join(lines, "\n")
}
