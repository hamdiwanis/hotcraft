package session

import (
	"cmp"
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
	bare    map[string]bool // those of them that lack the rest of what is there
	copies  map[string]bool // files that aren't links, or weren't there
	changed []string
	whole   bool // no file that is known is a link, so none can change
}

// crowd is how much a folder above the project can have, such as /tmp, before
// it's left out. Links take long to make and delete.
const crowd = 500

// reflect returns a replica without the changes since the program was read.
func (t *basis) reflect(tmp string, whole bool) (*replica, error) {
	t.reflecting.Lock()
	defer t.reflecting.Unlock()
	changed := t.changed(slices.Collect(maps.Keys(t.files)))
	if n := len(t.replicas); n > 0 && slices.Equal(t.replicas[n-1].changed, changed) && (t.replicas[n-1].whole || !whole) && !missing(t.replicas[n-1].root) {
		return t.replicas[n-1], nil
	}
	root, err := folder(tmp, "m")
	if err != nil {
		return nil, err
	}
	root = resolve(root)                                   // as the compiler may name it
	root += "/" + strings.Repeat("m", 64-(len(root)+1)%64) // what comes after a string with it stays as aligned as it was
	m := &replica{root: root, folders: map[string]bool{}, bare: map[string]bool{}, copies: map[string]bool{}, changed: changed, whole: whole}
	t.replicas = append(t.replicas, m)
	links := map[string]string{}
	var within func(dir string)
	within = func(dir string) {
		for ; !m.folders[dir]; dir = filepath.Dir(dir) {
			m.folders[dir] = true
			if to := resolve(dir); to != dir {
				links[dir] = to
				within(to)
			}
		}
	}
	used := map[string]bool{}
	use := func(dir string) {
		used[dir], used[resolve(dir)] = true, true
		within(dir)
	}
	real := func(f string) string {
		dir := filepath.Dir(f)
		return filepath.Join(cmp.Or(links[dir], dir), filepath.Base(f))
	}
	for f, v := range t.files {
		use(filepath.Dir(f))
		m.copies[f], m.copies[real(f)] = v == version{}, v == version{}
	}
	for _, u := range t.units {
		for _, d := range u.Folders() {
			use(d)
		}
	}
	texts := map[string][]byte{}
	for f, text := range t.texts {
		is := compdb.Redirect(text, m.path)
		if whole || len(is) != len(text) || slices.Contains(changed, f) {
			texts[f], m.copies[f], m.copies[real(f)] = is, true, true
		}
	}
	for d := range m.folders {
		if links[d] == "" {
			if err := os.MkdirAll(root+d, 0o700); err != nil {
				return nil, err
			}
		}
	}
	for d, to := range links {
		os.Symlink(root+to, root+real(d))
	}
	// This comes before the links to the project, or it could go through one.
	for f, text := range texts {
		if err := os.WriteFile(root+real(f), text, 0o600); err != nil {
			return nil, err
		}
		then := time.Unix(0, t.files[f].changed) // for __TIMESTAMP__
		os.Chtimes(root+real(f), then, then)
	}
	for d := range m.folders {
		if links[d] != "" {
			continue
		}
		list, _ := os.ReadDir(d)
		if !used[d] && len(list) > crowd {
			m.bare[d] = true
			continue
		}
		for _, e := range list {
			if p := filepath.Join(d, e.Name()); !m.copies[p] {
				os.Symlink(p, root+p)
			}
		}
	}
	return m, nil
}

// resolve returns the name of a folder without links. It may not exist.
func resolve(dir string) string {
	if to, err := filepath.EvalSymlinks(dir); err == nil {
		return to
	}
	return filepath.Join(resolve(filepath.Dir(dir)), filepath.Base(dir))
}

// path returns where a file is now, for an absolute path.
func (m *replica) path(path string) string {
	if p := filepath.Clean(path); m.has(p) {
		return m.root + p
	}
	return path
}

func (m *replica) has(path string) bool {
	dir := filepath.Dir(path)
	return m.folders[path] || m.folders[dir] && !m.bare[dir]
}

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
