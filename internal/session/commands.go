package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

var ErrUnknown = errors.New("hcc doesn't know how the program is compiled")

func (s *Session) commands(db string, im *image.Image, libs []*image.Image) (entries []compdb.Entry, missing []string, err error) {
	if !record.Is(db) {
		entries, err = compdb.Load(db)
		if err == nil && len(entries) == 0 {
			err = fmt.Errorf("compile_commands.json lists no C or C++ files")
		}
		return entries, nil, err
	}
	have := map[string]bool{}
	for _, im := range append([]*image.Image{im}, libs...) {
		some, lost, err := record.Load(db, im.Path, im.Sources(), s.settings.jobs(), func(dir string, args []string) error {
			_, err := s.exec(s.ctx, dir, args)
			return err
		})
		if err != nil {
			return nil, nil, err
		}
		for _, e := range some {
			if key := fmt.Sprintf("%q", e); !have[key] {
				have[key] = true
				e.Respond()
				entries = append(entries, e)
			}
		}
		missing = append(missing, lost...)
	}
	slices.Sort(missing)
	missing = slices.Compact(missing)
	inside := func(e compdb.Entry) bool { _, part := im.Find(e.Source); return part }
	if !slices.ContainsFunc(entries, inside) && !slices.ContainsFunc(libs, func(l *image.Image) bool { return len(inLibrary(entries, l)) > 0 }) {
		return nil, missing, ErrUnknown
	}
	return entries, missing, nil
}

func ignorePCH(ctx context.Context, entries []compdb.Entry) {
	clang := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		k := strings.Join(e.Compiler(), " ")
		if _, ok := clang[k]; !ok {
			is, err := isClang(ctx, *e)
			clang[k] = is || err != nil
		}
		e.IgnorePCH(clang[k])
	}
}

// unread are the program's sources that hotcraft has no command for.
type unread struct {
	files   []string
	changes []string // saves that the program lacks because of that
}

// of is how many sources the program has.
func (s *Session) Unread() (files []string, of int) {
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
	for f, v := range versions(missing) {
		if s.disk != nil && v.changed > s.disk.version.changed && !record.Compiled(db, f) {
			out = append(out, f)
		}
	}
	return out
}
