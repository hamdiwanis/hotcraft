package child

import (
	"os"
	"path/filepath"
	"strings"
)

// processes doesn't need ps, which small containers lack.
func processes() (out []process) {
	paths, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range paths {
		b, _ := os.ReadFile(p)
		s := string(b)
		pid, _, _ := strings.Cut(s, " ")
		if f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]); len(f) > 19 && f[0] != "Z" && f[0] != "X" {
			out = append(out, process{number(pid), number(f[1]), number(f[2]), f[19]})
		}
	}
	return out
}
