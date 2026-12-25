package session

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// replica is a copy of the project's folders in which the files are as they were
// when the program was read. Most of them are links: they haven't changed.
type replica struct {
	root    string
	folders map[string]bool // that are in it themselves
	copies  map[string]bool // files that aren't links, or weren't there
	changed []string
}

// reflect returns a replica without the changes since the program was read.
func (t *basis) reflect(tmp string) (*replica, error) {
	t.reflecting.Lock()
	defer t.reflecting.Unlock()
	changed := t.changed(slices.Collect(maps.Keys(t.files)))
	if n := len(t.replicas); n > 0 && slices.Equal(t.replicas[n-1].changed, changed) {
		return t.replicas[n-1], nil
	}
	root, err := os.MkdirTemp(tmp, "m")
	if err != nil {
		return nil, err
	}
	root += "/" + strings.Repeat("m", 64-(len(root)+1)%64) // what comes after a string with it stays as aligned as it was
	m := &replica{root: root, folders: map[string]bool{}, copies: map[string]bool{}, changed: changed}
	t.replicas = append(t.replicas, m)
	within := func(dir string) {
		for ; !m.folders[dir]; dir = filepath.Dir(dir) {
			m.folders[dir] = true
		}
	}
	for f, v := range t.files {
		within(filepath.Dir(f))
		m.copies[f] = v == version{}
	}
	for _, u := range t.units {
		for _, d := range u.Folders() {
			within(d)
		}
	}
	texts := map[string][]byte{}
	for f, text := range t.texts {
		is := compdb.Redirect(text, m.path)
		if len(is) != len(text) || slices.Contains(changed, f) {
			texts[f], m.copies[f] = is, true
		}
	}
	for _, d := range slices.Sorted(maps.Keys(m.folders)) {
		if err := os.MkdirAll(root+d, 0o700); err != nil {
			return nil, err
		}
		list, _ := os.ReadDir(d)
		for _, e := range list {
			if p := filepath.Join(d, e.Name()); !m.folders[p] && !m.copies[p] {
				os.Symlink(p, root+p)
			}
		}
	}
	for f, text := range texts {
		if err := os.WriteFile(root+f, text, 0o600); err != nil {
			return nil, err
		}
		then := time.Unix(0, t.files[f].changed) // for __TIMESTAMP__
		os.Chtimes(root+f, then, then)
	}
	return m, nil
}

// path returns where a file is now, for an absolute path.
func (m *replica) path(path string) string {
	if p := filepath.Clean(path); m.has(p) {
		return m.root + p
	}
	return path
}

func (m *replica) has(path string) bool { return m.folders[path] || m.folders[filepath.Dir(path)] }

// reflected says how a unit is compiled in a replica.
type reflected struct {
	*replica
	of     *unit
	beyond []string // what the compiler didn't take from the replica
}

func (m *replica) unit(u *unit) *unit {
	return &unit{Entry: u.Under(m.root, m.has), optimised: u.optimised, in: &reflected{replica: m, of: u}}
}

// names returns the real names of files that a compile has read.
func (r *reflected) names(files []string) []string {
	var out []string
	for _, f := range files {
		if p, ok := strings.CutPrefix(f, r.root+"/"); ok {
			out = append(out, "/"+p)
		} else {
			out, r.beyond = append(out, f), append(r.beyond, f)
		}
	}
	return out
}

// text returns a file as the unit's compiler sees it.
func (u *unit) text(name string) ([]byte, error) {
	if u.in != nil {
		name = u.in.path(name)
	}
	return os.ReadFile(name)
}

// real returns which of these files the compiler saw as they are now.
func (r *reflected) real(files []string) []string {
	return append(slices.DeleteFunc(slices.Clone(files), func(f string) bool { return r.copies[f] }), r.beyond...)
}
