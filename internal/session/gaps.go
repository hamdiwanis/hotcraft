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
	full  map[string]int64     // places that filled returned, and the time of their file
	lost  map[string]time.Time // headers that are missing, and since when
	told  map[string]bool      // those of a save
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
	since := g.at
	g.at = time.Now().Add(-coarse)
	same := len(units) == len(g.units)
	for i, u := range units {
		if u.last.file != nil && u.scanned != u.last.file {
			files, absent := scan.Headers(&u.Entry)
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

// miss takes note of the headers that don't exist: those without a stamp.
func (s *Session) miss(stamps map[string]string) {
	g := &s.gaps
	if g.lost == nil {
		g.lost, g.told = map[string]time.Time{}, map[string]bool{}
	}
	for _, f := range s.all.of(s.units) {
		if st, ok := stamps[f]; !ok {
			continue
		} else if st != "" {
			delete(g.lost, f)
			delete(g.told, f)
		} else if _, ok := g.lost[f]; !ok && !g.told[f] {
			g.lost[f] = time.Now()
		}
	}
}

// Removed returns the headers that were deleted, which no save has had yet.
// Editors delete a file for a moment, so it takes a little. A build that is
// cleaned deletes headers too, but also the object files.
func (s *Session) Removed() (out []string) {
	for f, since := range s.gaps.lost {
		if time.Since(since) <= lookEvery || !missing(f) {
			continue
		}
		if slices.ContainsFunc(s.units, func(u *unit) bool {
			return u.Source != f && slices.Contains(u.deps, f) && (len(u.objects) == 0 || !slices.ContainsFunc(u.objects, missing))
		}) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// Late is Arrived and Miss for somebody who asks right after a header came or
// was deleted.
func (s *Session) Late(stamps map[string]string) []string {
	s.Miss(stamps)
	for f, since := range s.gaps.lost {
		if missing(f) {
			time.Sleep(time.Until(since.Add(lookEvery + time.Millisecond)))
		}
	}
	s.around.looked = time.Time{}
	return s.Arrived()
}

func (g *gaps) tell(files map[string]bool) {
	for f := range files {
		if _, ok := g.lost[f]; ok {
			delete(g.lost, f)
			g.told[f] = true
		}
	}
}
