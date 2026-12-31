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
		files := apiece(here, there)
		l.also = append(l.also, src)
		l.reason("%s and %s each have a function %s, and the program has only one of them. Give one of them another name", files[0], files[1], a.Name())
		return true
	}
	return false
}

// rival is twin for a function of which the loader would have two modules use
// one copy.
func (l *linker) rival(source string, f *obj.File, a *obj.Atom, fp string) bool {
	s := a.Names[0]
	if a.Kind != obj.Text || !s.Weak || !visible(s) || len(l.peers) == 0 || l.oldFP(source, s.Name) == fp {
		return false
	}
	here := f.Places[s.Name].File
	for _, p := range l.peers {
		for _, src := range slices.Sorted(maps.Keys(p.objects)) {
			o := p.objects[src]
			d, there := o.Defs[s.Name], o.Places[s.Name].File
			copied := filepath.Base(here) == filepath.Base(there) && distinct(here, source) // a header
			if p.Unsure[src] != nil || !visible(d) || !d.Weak || !distinct(here, there) || copied || o.Fingerprint(d.Atom) == fp || reaches(a, d.Atom) || l.bond(p, s) != One {
				continue
			}
			last, own := l, s
			if p.index > l.index {
				last, own = p, d
			}
			if own.Shut || last.Binds != nil && last.Binds() {
				continue
			}
			files := apiece(here, there)
			l.reason("%s and %s each have a function %s, and a new build would use only one of them, also in %s. Give one of them another name", files[0], files[1], s.Name, last.title())
			return true
		}
	}
	return false
}

// apiece returns two files as a message names them.
func apiece(a, b string) []string {
	files := []string{filepath.Base(a), filepath.Base(b)}
	if files[0] == files[1] {
		files = []string{a, b}
	}
	slices.Sort(files)
	return files
}

// reaches reports whether two functions use the same, but in another way, as
// with and without -fPIC.
func reaches(a, b *obj.Atom) bool {
	return !slices.EqualFunc(a.Relocs, b.Relocs, func(r, o obj.Reloc) bool { return r.Kind == o.Kind }) &&
		slices.EqualFunc(a.Relocs, b.Relocs, func(r, o obj.Reloc) bool { return r.Sym != nil && o.Sym != nil && r.Sym.Name == o.Sym.Name })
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
