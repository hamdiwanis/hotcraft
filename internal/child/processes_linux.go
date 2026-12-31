package child

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// processes doesn't need ps, which small containers lack.
func processes() (out []process) {
	paths, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range paths {
		b, _ := os.ReadFile(p)
		s := string(b)
		pid, _, _ := strings.Cut(s, " ")
		if f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]); len(f) > 19 && f[0] != "Z" && f[0] != "X" {
			used := 0
			for _, n := range f[11:15] {
				used += number(n)
			}
			out = append(out, process{number(pid), number(f[1]), number(f[2]), f[19], time.Duration(used) * time.Second / 100})
		}
	}
	return out
}
