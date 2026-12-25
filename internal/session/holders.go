package session

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/link"
)

// holders returns the reasons why constants can't move: the program has
// stored a pointer to the old copy.
func (s *Session) holders(patches []*link.Patch) (reasons []string, err error) {
	var moved []link.Moved
	for _, p := range patches {
		moved = append(moved, p.Moved...)
	}
	if len(moved) == 0 {
		return nil, nil
	}
	var into [][2]uint64
	for _, m := range moved {
		into = append(into, [2]uint64{m.From, m.To})
	}
	found, err := s.Conn.Pointers(into)
	if err != nil {
		return nil, err
	}
	at := map[uint64]uint64{}
	var places []uint64
	for _, f := range found {
		name, known := "", false
		for _, m := range s.modules() {
			if !known {
				name, known = m.prog.Variable(f[0])
			}
		}
		if slices.ContainsFunc(into, func(m [2]uint64) bool { return f[0] >= m[0] && f[0] < m[1] }) || !known && (s.pooled(f[0]) || s.describes(f[0])) {
			continue
		}
		if !known {
			places = append(places, f[0])
			at[f[0]] = f[1]
			continue
		}
		reasons = append(reasons, name+" points to "+constant(moved, f[1])+", which changed")
	}
	if len(places) > 0 && s.pauser != nil && s.fallback == "" {
		if places, err = s.pauser.Elsewhere(places); err != nil {
			return nil, err
		}
	}
	for _, a := range places {
		reasons = append(reasons, "the program has stored a pointer to "+constant(moved, at[a])+", which changed")
	}
	slices.Sort(reasons)
	return slices.Compact(reasons), nil
}

func constant(moved []link.Moved, p uint64) string {
	i := slices.IndexFunc(moved, func(m link.Moved) bool { return p >= m.From && p < m.To })
	return moved[i].Name
}
