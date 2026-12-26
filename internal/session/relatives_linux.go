package session

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// processes is a look at what runs.
type processes struct{}

func look() processes { return processes{} }

func (processes) all() (pids []int) {
	d, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	for _, n := range names {
		if pid, err := strconv.Atoi(n); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (processes) parent(pid int) int {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	// What follows the name, which is in parentheses, is the state and the parent.
	if f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:])); len(f) > 1 {
		n, _ := strconv.Atoi(f[1])
		return n
	}
	return 0
}

// exe is the path of a process's executable, and file is where to find that
// even if there is another one by now.
func (processes) exe(pid int) string {
	path, _ := os.Readlink(pause.Proc(pid, "exe"))
	return strings.TrimSuffix(path, " (deleted)")
}

func (processes) file(pid int) string { return pause.Proc(pid, "exe") }

func (p processes) name(pid int) string { return p.exe(pid) }

// mapped lists the libraries of a process, and says which ones were replaced.
func (processes) mapped(pid int) map[string]bool {
	b, _ := os.ReadFile(pause.Proc(pid, "maps"))
	files := map[string]bool{}
	for l := range strings.Lines(string(b)) {
		if i := strings.IndexByte(l, '/'); i > 0 {
			path, replaced := strings.CutSuffix(strings.TrimSpace(l[i:]), " (deleted)")
			files[path] = replaced
		}
	}
	return files
}

// orphan reports whether a process comes from the program with this socket,
// although the one in between may have ended. The environment has it.
func (processes) orphan(pid int, socket string) bool {
	env, _ := os.ReadFile(pause.Proc(pid, "environ"))
	return bytes.Contains(env, []byte("HOTCRAFT_SOCKET="+socket+"\x00"))
}
