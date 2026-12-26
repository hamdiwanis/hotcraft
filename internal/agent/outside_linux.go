package agent

import (
	"fmt"
	"iter"
	"os"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// The names of the agent's threads.
const (
	serving = "hotcraft"
	hooking = "hotcraft-hooks"
)

func threadName(pid, tid int) string {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/comm", pid, tid))
	return strings.TrimSpace(string(b))
}

// threads goes through all threads but the first one, with their names. That of
// one that has just ended is empty.
func threads(pid int) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		tasks, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
		for _, t := range tasks {
			if tid, _ := strconv.Atoi(t.Name()); tid != pid && !yield(tid, threadName(pid, tid)) {
				return
			}
		}
	}
}

// alone reports whether nothing but the agent's threads is left of a process.
func alone(pid int) bool {
	if !pause.MainEnded(pid) {
		return false
	}
	own := map[string]bool{serving: false, hooking: false}
	for _, name := range threads(pid) {
		if seen, ours := own[name]; !ours || seen { // a thread that a hook starts has its name
			return false
		}
		own[name] = true
	}
	return own[serving]
}

// filters returns how many filters a thread has for its system calls (seccomp).
// An old kernel only says whether it has some.
func filters(pid, tid int) int {
	mode, n := pause.Filters(pid, tid)
	if mode == 0 {
		return 0
	}
	return max(n, 1)
}

// met notes which thread answers. Before the agent has its own, another does.
func (a *Conn) met(tid int) {
	if threadName(int(a.PID), tid) == serving {
		a.tid = tid
	}
}

// restricted reports whether the program has restricted the system calls of the
// agent's thread since hcc connected. The next request could end it then.
func (a *Conn) restricted() bool {
	pid := int(a.PID)
	if a.tid != 0 {
		return filters(pid, a.tid) > a.filters
	}
	for tid, name := range threads(pid) {
		if name == serving && filters(pid, tid) > a.filters {
			return true
		}
	}
	return false
}
