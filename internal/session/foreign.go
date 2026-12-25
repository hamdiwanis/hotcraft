package session

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

// foreign returns the sources that hotcraft can't compile, such as
// assembly, with the reason for a restart. A source whose object file is
// gone counts as the program's.
func foreign(db string, ims []*image.Image) (in map[string]string, others []string, err error) {
	in = map[string]string{}
	if record.Is(db) {
		for _, im := range ims {
			for _, p := range im.Sources() {
				if l := compdb.Language(p); l != "" && filepath.IsAbs(p) {
					in[p] = cannot(p, l)
				}
			}
		}
		return in, nil, nil
	}
	all, err := compdb.Others(db)
	for _, e := range all {
		f, err := obj.Open(e.Object())
		if err == nil && !slices.ContainsFunc(slices.Collect(maps.Values(f.Defs)), func(s *obj.Sym) bool {
			return s.Global && s.Atom != nil && slices.ContainsFunc(ims, func(im *image.Image) bool {
				_, ok := im.Globals[s.Name]
				return ok || im.Library.Names[s.Name]
			})
		}) {
			others = append(others, e.Source)
			continue
		}
		for _, p := range append(e.Binaries(), e.Source) {
			in[p] = cannot(e.Source, compdb.Language(e.Source))
		}
	}
	return in, others, err
}

func cannot(source, language string) string {
	return fmt.Sprintf("%s is %s, which hotcraft can't patch", filepath.Base(source), language)
}

// refused returns why a save can't be patched, whatever changed in it.
func (s *Session) refused(files map[string]bool) []string {
	var out []string
	for _, f := range slices.Sorted(maps.Keys(files)) {
		if why := s.foreign[f]; why != "" && !slices.Contains(out, why) {
			out = append(out, why)
		}
	}
	return out
}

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
