package pause

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// Filters returns how many filters a thread has for its system calls (seccomp),
// with those of its container. That is math.MaxInt if the kernel doesn't tell
// (before 5.9), or if the thread may do next to nothing.
func Filters(pid, tid int) int {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid))
	return filters(string(b))
}

func filters(status string) int {
	get := func(name string) (int, error) {
		_, s, _ := strings.Cut(status, "\n"+name+":")
		s, _, _ = strings.Cut(s, "\n")
		return strconv.Atoi(strings.TrimSpace(s))
	}
	const filter = 2 // SECCOMP_MODE_FILTER
	mode, _ := get("Seccomp")
	n, err := get("Seccomp_filters")
	if mode == 0 {
		return 0
	} else if mode != filter || err != nil {
		return math.MaxInt
	}
	return n
}

// Restricted reports whether a thread may have filters that hcc hasn't. Others
// are the container's.
func Restricted(pid, tid int) bool {
	return beyond(Filters(pid, tid), Filters(os.Getpid(), os.Getpid()))
}

func beyond(n, ours int) bool { return n > ours || n == math.MaxInt }
