package session

import (
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// gaps are the places where the compiler would find a file, if there was one:
// what __has_include asks for, or a header that hides another one. Most of them
// are in few folders, so only those are looked at.
type gaps struct {
	at    time.Time // of the latest scan
	units []*unit
	lists [][]string
	of    map[string][]*unit // by place
	dirs  map[string]*spot
	full  map[string]int64 // places that filled returned, and the time of their file
	asked time.Time        // when object files were looked for
}

type spot struct {
	changed int64
	has     map[string][]string // places, by what is missing in the folder: they themselves or a folder on the way
}

// scan finds out where units have gaps, if they were compiled since.
func (g *gaps) scan(units []*unit) {
	scan := &compdb.Scan{Read: func(path string) []byte {
		b, _ := os.ReadFile(path)
		return b
	}}
	last := g.at
	g.at = time.Now().Add(-coarse)
	same := len(units) == len(g.units)
	for i, u := range units {
		if u.last.file != nil && u.scanned != u.last.file {
			files, absent := scan.Headers(&u.Entry)
			since := last
			if !u.last.began.IsZero() {
				since = u.last.began.Add(-coarse)
			}
			for _, f := range files {
				if !since.IsZero() && !slices.Contains(u.deps, f) && touched(f) > since.UnixNano() {
					absent = append(absent, f) // it came after the compile
				}
			}
			u.absent, u.scanned = absent, u.last.file
		}
		same = same && g.units[i] == u && len(g.lists[i]) == len(u.absent) && (len(u.absent) == 0 || &g.lists[i][0] == &u.absent[0])
	}
	if same {
		return
	}
	g.units, g.lists, g.of, g.dirs = slices.Clone(units), nil, map[string][]*unit{}, map[string]*spot{}
	for _, u := range units {
		g.lists = append(g.lists, u.absent)
		for _, f := range u.absent {
			if g.of[f] = append(g.of[f], u); len(g.of[f]) == 1 && (g.full[f] == 0 || g.full[f] != touched(f)) {
				g.put(f)
			}
		}
	}
}

func (g *gaps) put(path string) {
	at, dir := path, filepath.Dir(path)
	for g.dirs[dir] == nil && missing(dir) {
		at, dir = dir, filepath.Dir(dir)
	}
	d := g.dirs[dir]
	if d == nil {
		d = &spot{has: map[string][]string{}} // looked at once in any case
		g.dirs[dir] = d
	}
	d.has[at] = append(d.has[at], path)
}

// filled returns the places that have a file now.
func (g *gaps) filled() (out []string) {
	var on []string
	for dir, d := range g.dirs {
		now := touched(dir)
		if now == d.changed {
			continue
		}
		if d.changed = now; just(now) {
			d.changed = 0
		}
		for at, places := range d.has {
			if missing(at) {
				continue
			}
			delete(d.has, at)
			for _, f := range places {
				if missing(f) {
					on = append(on, f)
				} else {
					out = append(out, f)
				}
			}
		}
	}
	for _, f := range on {
		g.put(f)
	}
	for _, f := range out {
		if g.full == nil {
			g.full = map[string]int64{}
		}
		g.full[f] = touched(f)
	}
	slices.Sort(out)
	return out
}

// gained returns the units that may get one of these files now.
func (g *gaps) gained(files map[string]bool) map[*unit]bool {
	out := map[*unit]bool{}
	for f := range files {
		for _, u := range g.of[f] {
			out[u] = !slices.Contains(u.deps, f)
		}
	}
	return out
}

// built takes note of the object files that there are.
func (g *gaps) built(units []*unit) {
	if time.Since(g.asked) < 2*time.Second {
		return
	}
	for _, u := range units {
		for _, o := range u.objects {
			if !slices.Contains(u.built, o) && !missing(o) {
				u.built = append(u.built, o)
			}
		}
	}
	g.asked = time.Now()
}

// cleaned reports whether an object file is gone that was there.
func (u *unit) cleaned() bool {
	return slices.ContainsFunc(u.built, func(o string) bool { return slices.Contains(u.objects, o) && missing(o) })
}

// replaced reports whether the compiler takes another header now that a file is gone.
func (u *unit) replaced(file string) bool {
	scan := &compdb.Scan{Read: func(path string) []byte {
		b, _ := os.ReadFile(path)
		return b
	}}
	files, absent := scan.Headers(&u.Entry)
	return slices.Contains(absent, file) && slices.ContainsFunc(files, func(f string) bool {
		return filepath.Base(f) == filepath.Base(file) && !slices.Contains(u.deps, f)
	})
}

// Removed reports whether a file that is missing is a header that matters. A build
// that is cleaned deletes headers too, but also the object files. The next build
// brings them back, unless another header has taken the place.
func (s *Session) Removed(file string) bool {
	is := map[string]bool{file: true}
	return slices.ContainsFunc(s.units, func(u *unit) bool { return u.Source != file && u.uses(is) && (!u.cleaned() || u.replaced(file)) })
}
