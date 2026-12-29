package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

var ErrUnknown = errors.New("hcc doesn't know how the program is compiled")

func (s *Session) commands(db string, from compdb.Files, im *image.Image, libs []*image.Image) (entries []compdb.Entry, missing []string, err error) {
	if !record.Is(db) {
		entries, err = compdb.Load(db, from)
		if err == nil && len(entries) == 0 {
			err = fmt.Errorf("compile_commands.json lists no C or C++ files")
		}
		return entries, nil, err
	}
	have := map[string]bool{}
	for _, im := range append([]*image.Image{im}, libs...) {
		some, lost, err := record.Load(db, im.Path, im.Sources(), s.settings.jobs(), from, func(dir string, args []string) error {
			_, err := s.exec(s.ctx, dir, args)
			return err
		})
		if err != nil {
			return nil, nil, err
		}
		for _, e := range some {
			if key := e.Key(); !have[key] {
				have[key] = true
				entries = append(entries, e)
			}
		}
		missing = append(missing, lost...)
	}
	compdb.Relink(entries)
	slices.Sort(missing)
	missing = slices.Compact(missing)
	inside := func(e compdb.Entry) bool { _, part := im.Find(e.Source); return part }
	if !slices.ContainsFunc(entries, inside) && !slices.ContainsFunc(libs, func(l *image.Image) bool { return len(inLibrary(entries, l)) > 0 }) {
		return nil, missing, ErrUnknown
	}
	return entries, missing, nil
}

// unread are the program's sources that hotcraft has no command for.
type unread struct {
	files   []string
	changes []string // saves that the program lacks because of that
}

// of is how many sources the program has.
func (s *Session) Unread() (files []string, of int) {
	if s.units == nil && s.tried != nil {
		return s.tried.unread.files, len(s.tried.units) + len(s.tried.unread.files)
	}
	return s.unread.files, len(s.units) + len(s.unread.files)
}

// A header may be used in one of the files too.
func (r *unread) saved(files map[string]bool, units []*unit) {
	if len(r.files) == 0 {
		return
	}
	for f := range files {
		why := ""
		switch {
		case slices.Contains(r.files, f):
			why = "hcc doesn't know how " + filepath.Base(f) + " is compiled"
		case !slices.ContainsFunc(units, func(u *unit) bool { return u.Source == f }):
			why = filepath.Base(f) + " may be used by files that hcc can't compile, such as " + filepath.Base(r.files[0])
		}
		if why != "" && !slices.Contains(r.changes, why) {
			r.changes = append(r.changes, why)
		}
	}
}

// Some builds link the program every time, so being newer proves nothing.
func (s *Session) leftOut(db string, missing []string) (out []string) {
	if s.disk == nil {
		return nil
	}
	for _, f := range newer(missing, time.Unix(0, s.disk.version.changed)) {
		if !record.Compiled(db, f) {
			out = append(out, f)
		}
	}
	return out
}
