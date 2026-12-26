package pause

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Sharing returns another process that uses the memory of this one, or 0. A
// program makes one with clone(CLONE_VM), and it isn't in the list of threads.
// The processes in except have memory of their own.
func Sharing(pid int, except map[int]bool) int {
	d, err := os.Open("/proc")
	if err != nil {
		return 0
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	p := sharer(pid)
	for _, name := range names {
		if other, err := strconv.Atoi(name); err == nil && other != pid && !except[other] {
			if is, _ := p.shares(other); is {
				return other
			}
		}
	}
	return 0
}

// Shares reports whether two processes use the same memory, and whether that is
// certain.
func Shares(pid, other int) (is, sure bool) { return sharer(pid).shares(other) }

// Latest returns the number of the process or thread that was made last, or 0
// if that isn't known. As long as it stays the same, there is no new one.
func Latest() int {
	b, _ := os.ReadFile("/proc/loadavg")
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(f[len(f)-1])
	return n
}

// process is one with the number of a thread that hasn't ended: only those have
// memory.
type process struct {
	tid  int
	kcmp bool // containers often don't allow it
	was  usage
}

func sharer(pid int) process {
	p := process{tid: pid}
	if ended(pid, pid) {
		tids, _ := (&tracer{pid: pid}).tids()
		if i := slices.IndexFunc(tids, func(tid int) bool { return !ended(pid, tid) }); i >= 0 {
			p.tid = tids[i]
		}
	}
	p.kcmp, p.was = kcmp(p.tid, p.tid), used(p.tid)
	return p
}

func (p process) shares(pid int) (is, sure bool) {
	if p.kcmp {
		return kcmp(p.tid, pid), true
	}
	for range 20 {
		other := used(pid)
		if other.size == "" || other.code != p.was.code || other.stack != p.was.stack {
			return false, true
		}
		if now := used(p.tid); now == p.was {
			return other == now, other != now
		} else {
			p.was = now
		}
	}
	return true, false
}

// usage is how much memory a process has, how much of it is in use, and where
// its code and its first stack are.
type usage struct{ size, used, code, stack string }

func used(pid int) usage {
	if f := stat(fmt.Sprintf("/proc/%d/stat", pid)); len(f) > 25 {
		return usage{f[20], f[21], f[23], f[25]}
	}
	return usage{}
}

func kcmp(a, b int) bool {
	const memory = 1 // KCMP_VM
	r, _, e := syscall.Syscall6(sysKcmp, uintptr(a), uintptr(b), memory, 0, 0, 0)
	return e == 0 && r == 0
}
