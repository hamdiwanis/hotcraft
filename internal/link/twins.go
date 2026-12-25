package link

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// twin refuses to change or add an inline function if another file has one with
// the same name from another place in the sources. The program has only one of
// them, and linkers don't say which.
func (l *linker) twin(source string, f *obj.File, a *obj.Atom, fp string) bool {
	if a.Kind != obj.Text || !a.Names[0].Weak || l.oldFP(source, a.Name()) == fp {
		return false
	}
	for src, o := range l.objects {
		if src != source && strong(o, a.Name()) {
			return false // the program has that one
		}
	}
	here := f.Places[a.Name()].File
	for _, src := range slices.Sorted(maps.Keys(l.objects)) {
		o := l.objects[src]
		there := o.Places[a.Name()].File
		if src == source || !defines(o, a.Name()) || !distinct(here, there) || o.Fingerprint(o.Defs[a.Name()].Atom) == fp {
			continue
		}
		files := []string{filepath.Base(here), filepath.Base(there)}
		if files[0] == files[1] {
			files = []string{here, there}
		}
		slices.Sort(files)
		l.also = append(l.also, src)
		l.reason("%s and %s each have a function %s, and the program has only one of them. Give one of them another name", files[0], files[1], a.Name())
		return true
	}
	return false
}

// distinct reports whether two paths, perhaps relative to different folders, are
// certainly not the same file.
func distinct(a, b string) bool {
	up := func(p string) string {
		p = filepath.Clean(p)
		for strings.HasPrefix(p, "../") {
			p = p[3:]
		}
		return "/" + strings.TrimPrefix(p, "/")
	}
	return a != "" && b != "" && !strings.HasSuffix(up(a), up(b)) && !strings.HasSuffix(up(b), up(a))
}
