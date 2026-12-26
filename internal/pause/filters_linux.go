package pause

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Filters returns how a thread's system calls are restricted (seccomp): the mode,
// 0 if they aren't, and how many filters there are, -1 if the kernel doesn't say.
// Those of a container count too.
func Filters(pid, tid int) (mode, count int) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid))
	get := func(name string) int {
		_, s, _ := strings.Cut(string(b), "\n"+name+":")
		s, _, _ = strings.Cut(s, "\n")
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return -1
		}
		return n
	}
	return max(get("Seccomp"), 0), get("Seccomp_filters")
}
