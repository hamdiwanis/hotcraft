package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// alone reports whether nothing but the agent's threads is left of a process.
func alone(pid int) bool {
	if !pause.MainEnded(pid) {
		return false
	}
	dir := fmt.Sprintf("/proc/%d/task", pid)
	tasks, err := os.ReadDir(dir)
	own := map[string]bool{"hotcraft": false, "hotcraft-hooks": false}
	for _, t := range tasks {
		if t.Name() == strconv.Itoa(pid) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, t.Name(), "comm"))
		name := strings.TrimSpace(string(b))
		if seen, ours := own[name]; err != nil || !ours || seen { // a thread that a hook starts has its name
			return false
		}
		own[name] = true
	}
	return err == nil && own["hotcraft"]
}
