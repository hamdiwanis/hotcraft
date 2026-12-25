package session

import (
	"cmp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// run is what is known about the calls of a function's new code.
type run struct {
	at      uint64      // the function that leads there
	patch   int         // the number of the patch that the code is from
	recast  bool        // its callers were patched with it, and it has no mark
	inlined []obj.Place // the functions that the compiler copied into it
	ran     bool
}

// Unrun asks the program which patched functions weren't called since. It
// returns their names, and brings Patched up to date. They aren't known as long
// as Look may still find one of them running.
func (s *Session) Unrun() (names []string, known bool) {
	if s.forks() {
		for i := range s.patched {
			s.patched[i].ran = true
		}
	}
	var wait []*Function
	marks := map[*Function]uint64{}
	for i := range s.patched {
		f := &s.patched[i]
		if f.ran || f.recast {
			continue
		}
		r := s.replaced[f.at]
		if f.ran = r == nil || r.live.mark == 0 || s.went(r); !f.ran {
			wait, marks[f] = append(wait, f), r.live.mark
		}
	}
	slices.SortFunc(wait, func(a, b *Function) int { return cmp.Compare(marks[a], marks[b]) })
	for len(wait) > 0 {
		const most = 4096
		from, n := marks[wait[0]], 1
		for n < len(wait) && marks[wait[n]] < from+most {
			n++
		}
		b, err := s.Conn.Read(from, marks[wait[n-1]]-from+1)
		if err != nil {
			return nil, false
		}
		for _, f := range wait[:n] {
			f.ran = b[marks[f]-from] != 0
		}
		wait = wait[n:]
	}
	judge(s.patched)
	for _, f := range s.patched {
		if !f.Unrun {
			continue
		}
		if r := s.replaced[f.at]; r != nil && slices.ContainsFunc(r.old, func(c *old) bool { return r.open(c) && !c.told }) {
			return nil, false
		}
		names = append(names, f.Name)
	}
	return names, true
}

// forks reports whether the program has forked. A fork may have run a function,
// and be gone.
func (s *Session) forks() bool { return s.Conn != nil && !s.Conn.Forks.None() }

// went reports whether a loop went on in the new code of a function.
func (s *Session) went(f *replaced) bool {
	return slices.ContainsFunc(f.old, func(o *old) bool {
		return o.way != nil && (o.way.to == f.live || slices.Contains(f.moved, o.way.to)) && s.taken(o.way)
	})
}

// judge finds out which functions didn't run. If one ran, so did its other
// copies: those of a header's static function in each file, those that the
// compiler specialised, and those that it put into a caller.
func judge(list []Function) {
	type function struct {
		obj.Place
		name string
	}
	of := func(f *Function) function {
		k := function{f.Place, f.Name}
		k.name, _, _ = strings.Cut(k.name, " [clone ")
		if !strings.Contains(k.name, "(") {
			k.name, _, _ = strings.Cut(k.name, ".")
		}
		if k.File == "" {
			k.File = f.of.unit.Source
		}
		return k
	}
	// The latest patch whose code ran.
	copies, places, all := map[function]int{}, map[obj.Place]int{}, 0
	for i := range list {
		if f := &list[i]; f.ran {
			copies[of(f)] = max(copies[of(f)], f.patch)
			for _, p := range f.inlined {
				places[p] = max(places[p], f.patch)
			}
			all = max(all, f.patch)
		}
	}
	for i := range list {
		f := &list[i]
		latest := max(copies[of(f)], places[f.Place])
		if f.recast { // only the functions that were patched with it can call it
			latest = max(latest, all)
		}
		f.Unrun = !f.ran && latest < f.patch
	}
}
