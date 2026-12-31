package session

import (
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// processes is a look at what runs, by process.
type processes map[int]struct {
	up   int
	path string // as it was started
}

func look() processes {
	b, _ := exec.Command("ps", "-axwwo", "pid=,ppid=,comm=").Output()
	p := processes{}
	for l := range strings.Lines(string(b)) {
		id, rest, _ := strings.Cut(strings.TrimSpace(l), " ")
		up, path, _ := strings.Cut(strings.TrimSpace(rest), " ")
		if pid, err := strconv.Atoi(id); err == nil {
			e := p[pid]
			e.up, _ = strconv.Atoi(up)
			e.path = strings.TrimSpace(path)
			p[pid] = e
		}
	}
	return p
}

func (p processes) all() []int { return slices.Collect(maps.Keys(p)) }

func (p processes) parent(pid int) int { return p[pid].up }

func (p processes) name(pid int) string { return p[pid].path }

func (p processes) exe(pid int) string {
	path := p[pid].path
	if !filepath.IsAbs(path) {
		files := loadedBy(pid)
		if len(files) == 0 {
			return ""
		}
		path = files[0]
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func (p processes) file(pid int) string { return p.exe(pid) }

// mapped lists the files that a process has loaded. Whether one was replaced
// since isn't known.
func (processes) mapped(pid int) map[string]bool {
	files := map[string]bool{}
	for _, f := range loadedBy(pid) {
		files[f] = false
	}
	return files
}

// loadedBy lists the executable of a process and then its libraries.
func loadedBy(pid int) (files []string) {
	b, _ := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn").Output()
	for l := range strings.Lines(string(b)) {
		if f, ok := strings.CutPrefix(strings.TrimSpace(l), "n"); ok {
			files = append(files, f)
		}
	}
	return files
}

func (processes) orphan(int, string) bool { return false }
