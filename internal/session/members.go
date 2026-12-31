package session

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// member is a file that the program was built from.
type member struct {
	compdb.Entry
	unit    int                  // of the program's image, or -1
	locals  map[string]image.Sym // nil if none were found
	objects []string             // what the build makes from it, for any program
	unsure  string               // why it can't be patched, or ""
	of      *unit
}

// members returns the entries that a program was built from, and the sources
// that only other programs of the project have.
func members(entries []compdb.Entry, im *image.Image) (in []*member, others []string) {
	groups := map[string][]*member{}
	var order []string
	without := elsewhere(entries, im)
	for _, e := range entries {
		units, part := im.Find(e.Source)
		part = part && !without[e.Source]
		if !part {
			others = append(others, e.Source)
			continue
		}
		if made := e.Interface(); len(units) == 0 && made != "" {
			units = im.Called(filepath.Base(made)) // that is what clang calls them
		}
		m, key := &member{Entry: e, unit: -1}, e.Source
		switch len(units) {
		case 0:
		case 1:
			m.unit = units[0]
			m.locals, key = im.Locals(m.unit), fmt.Sprint(m.unit)
		default:
			m.unsure = fmt.Sprintf("the program has %d source files called %s, and hcc can't tell them apart", len(units), filepath.Base(e.Source))
		}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], m)
	}
	for _, key := range order {
		in = append(in, choose(groups[key], im)...)
		for _, m := range groups[key] {
			others = append(others, m.Source)
		}
	}
	others = slices.DeleteFunc(others, func(s string) bool {
		return slices.ContainsFunc(in, func(m *member) bool { return m.Source == s })
	})
	slices.Sort(others)
	return in, slices.Compact(others)
}

// Traceless reports whether the program may have a file though nothing shows it, and
// takes note of that save: only a build brings what the file does at startup. builds
// says whether a restart can make one.
func (s *Session) Traceless(file string, builds bool) bool {
	if _, known := s.traceless[file]; known {
		return true
	}
	is := slices.ContainsFunc(s.entries, func(e compdb.Entry) bool {
		object := e.Made()
		if object == "" && slices.Contains(e.Args, "-c") {
			object = filepath.Join(e.Dir, strings.TrimSuffix(filepath.Base(e.Source), filepath.Ext(e.Source))+".o")
		}
		return e.Source == file && s.disk.image.Traceless(object)
	})
	if is && s.traceless == nil {
		s.traceless = map[string]bool{}
	}
	if is {
		s.traceless[file] = builds
	}
	return is
}

// elsewhere returns the sources whose object files the program wasn't linked from,
// as far as that can be told with -gsplit-dwarf.
func elsewhere(entries []compdb.Entry, im *image.Image) map[string]bool {
	if !im.Splits() {
		return nil
	}
	objects, out := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if o := e.Object(); o != "" {
			objects[o] = e.Splits()
		}
	}
	without := im.Without(objects)
	for _, e := range entries {
		is, ok := out[e.Source]
		out[e.Source] = without[e.Object()] && (is || !ok && !im.Describes(e.Source))
	}
	return out
}

// choose returns the entry that the program was built from. If it can't tell,
// it returns one for each source, marked as unsure.
func choose(group []*member, im *image.Image) []*member {
	objects := map[string][]string{}
	for _, m := range group {
		if o := m.Made(); o != "" {
			objects[m.Source] = append(objects[m.Source], o)
		}
	}
	if len(group) == 1 {
		group[0].objects = objects[group[0].Source]
		return group
	}
	best, most, tie := group[0], -1, false
	target := "/" + filepath.Base(im.Path) + ".dir/" // CMake's folder for the program's own objects
	for _, m := range group {
		n, ok := im.Fits(m.Made(), m.unit)
		switch {
		case !ok || n < most:
		case n > most:
			best, most, tie = m, n, false
		default:
			tie = tie || !best.Alike(m.Entry) && !sameCode(best.Made(), m.Made())
			if strings.Contains(m.Made(), target) {
				best = m
			}
		}
	}
	if most < 0 {
		tie = slices.ContainsFunc(group, func(m *member) bool { return !best.Alike(m.Entry) })
	}
	if tie {
		made := slices.DeleteFunc(slices.Clone(group), func(m *member) bool {
			is, _ := im.MadeFrom(m.Made(), m.unit)
			return !is
		})
		if len(made) > 0 && !slices.ContainsFunc(made, func(m *member) bool { return !made[0].Alike(m.Entry) && !sameCode(made[0].Made(), m.Made()) }) {
			best, tie = made[0], false
		}
	}
	if !tie {
		best.objects = objects[best.Source]
		return []*member{best}
	}
	var out []*member
	for _, m := range group {
		if slices.ContainsFunc(out, func(o *member) bool { return o.Source == m.Source }) {
			continue
		}
		m.objects = objects[m.Source]
		if m.unsure == "" {
			m.unsure = fmt.Sprintf("%s is built %d times with different options, and hcc can't tell which of them is in the program", filepath.Base(m.Source), len(m.objects))
			if len(objects) > 1 {
				m.unsure = fmt.Sprintf("the project has %d source files called %s, and hcc can't tell which of them is in the program (is it built without -g?)", len(objects), filepath.Base(m.Source))
			}
		}
		out = append(out, m)
	}
	return out
}

func sameCode(a, b string) bool {
	f, err := obj.Open(a)
	if err != nil {
		return false
	}
	g, err := obj.Open(b)
	if err != nil {
		return false
	}
	pairs, why := obj.Same(f, g)
	return why == "" && len(pairs) == 0
}
