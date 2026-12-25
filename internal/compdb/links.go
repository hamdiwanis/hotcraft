package compdb

import (
	"os"
	"path/filepath"
	"strings"
)

// links has the folders that are written with a "..".
type links map[string]string

// path returns the full name of a file as filepath.Clean does, except for a ".."
// behind a symbolic link: it leads to the folder that the link's target is in.
func (l links) path(dir, path string) string {
	if dir != "" && !filepath.IsAbs(path) {
		path = dir + "/" + path
	}
	i := strings.LastIndex(path+"/", "/../")
	if i < 0 {
		return filepath.Clean(path)
	}
	dir = path[:i+3]
	to, ok := l[dir]
	if !ok {
		to = filepath.Clean(dir)
		if real, err := filepath.EvalSymlinks(dir); err == nil && !same(real, to) {
			to = real
		}
		l[dir] = to
	}
	return filepath.Join(to, path[i+3:])
}

func same(a, b string) bool {
	x, err := os.Stat(a)
	y, bad := os.Stat(b)
	return err == nil && bad == nil && os.SameFile(x, y)
}
