package session

import (
	"errors"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/link"
)

// regroup adds the units that were refused together with one of the save. The
// program has none of their changes, and they may need each other.
func (s *Session) regroup(hit map[*unit]bool) {
	for _, u := range s.units {
		if hit[u] {
			for _, v := range u.with {
				hit[v] = hit[v] || slices.Contains(s.units, v)
			}
		}
	}
}

func (s *Session) together(units []*unit, err error) {
	var re *link.Restart
	for _, u := range units {
		if u.with = nil; errors.As(err, &re) {
			u.with = units
		}
	}
	for _, u := range s.units {
		if re != nil && slices.Contains(re.Also, u.Source) {
			u.with = append(slices.Clone(u.with), units...)
		}
	}
}
