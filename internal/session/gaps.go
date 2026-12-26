package session

import (
	"maps"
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
	lost  map[string]*loss
	told  map[string]*loss // those that a save has had
	asked time.Time        // when object files were looked for
}

// loss is a header that is missing. A compile without it doesn't name it anymore,
// but the program may still lack what that made.
type loss struct {
	since time.Time
	users map[string]bool // sources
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
		g.lost, g.told = map[string]*loss{}, map[string]*loss{}
	}
	for _, f := range append(slices.Collect(maps.Keys(g.lost)), s.all.of(s.units)...) {
		if st, ok := stamps[f]; !ok {
			continue
		} else if st != "" {
			delete(g.lost, f)
			delete(g.told, f)
		} else if g.lost[f] == nil && g.told[f] == nil {
			g.lost[f] = &loss{time.Now(), map[string]bool{}}
		}
	}
}

// note takes note of who uses the missing headers, before they are compiled.
func (g *gaps) note(units []*unit) {
	for f, l := range g.lost {
		for _, u := range units {
			if u.Source != f && slices.Contains(u.deps, f) {
				l.users[u.Source] = true
			}
		}
	}
}

// lacks reports whether a unit has to do without one of these files now.
func (g *gaps) lacks(u *unit, files map[string]bool) bool {
	for f := range files {
		for _, of := range []map[string]*loss{g.lost, g.told} {
			if l := of[f]; l != nil && l.users[u.Source] {
				return true
			}
		}
	}
	return false
}

// done says that units were compiled for a save that is over.
func (g *gaps) done(units map[*unit]bool) {
	for _, l := range g.lost {
		for u := range units {
			delete(l.users, u.Source)
		}
	}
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

// Removed returns the headers that were deleted, which no save has had yet.
// Editors delete a file for a moment, so it takes a little. A build that is
// cleaned deletes headers too, but also the object files.
func (s *Session) Removed() (out []string) {
	s.gaps.note(s.units)
	for f, l := range s.gaps.lost {
		if time.Since(l.since) <= lookEvery || !missing(f) {
			continue
		}
		if slices.ContainsFunc(s.units, func(u *unit) bool { return l.users[u.Source] && !u.cleaned() }) {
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
	for f, l := range s.gaps.lost {
		if missing(f) {
			time.Sleep(time.Until(l.since.Add(lookEvery + time.Millisecond)))
		}
	}
	s.around.looked = time.Time{}
	return s.Arrived()
}

// Tell says that a save with these files is over, and Recall that it has to be
// handled again.
func (s *Session) Tell(files map[string]bool)   { pass(files, s.gaps.lost, s.gaps.told) }
func (s *Session) Recall(files map[string]bool) { pass(files, s.gaps.told, s.gaps.lost) }

func pass(files map[string]bool, from, to map[string]*loss) {
	for f := range files {
		if l := from[f]; l != nil {
			delete(from, f)
			to[f] = l
		}
	}
}
