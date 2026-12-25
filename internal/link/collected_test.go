package link

import (
	"slices"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestCollected(t *testing.T) {
	type entry struct{ name, section string }
	file := func(entries ...entry) *obj.File {
		f := &obj.File{Defs: map[string]*obj.Sym{}}
		for _, e := range entries {
			a := &obj.Atom{Section: e.section, Size: 4}
			s := &obj.Sym{Name: e.name, Atom: a}
			a.Names = []*obj.Sym{s}
			f.Atoms, f.Defs[e.name] = append(f.Atoms, a), s
		}
		return f
	}
	was := file(entry{"f", ".text"}, entry{"one.12", "list"}, entry{"two", "list"})
	for _, c := range []struct {
		name string
		is   *obj.File
		same bool
	}{
		{"another number", file(entry{"g", ".text"}, entry{"f", ".text"}, entry{"one.7", "list"}, entry{"two", "list"}), true},
		{"a new entry", file(entry{"f", ".text"}, entry{"one.12", "list"}, entry{"two", "list"}, entry{"three", "list"}), false},
		{"another order", file(entry{"f", ".text"}, entry{"two", "list"}, entry{"one.12", "list"}), false},
		{"one less", file(entry{"f", ".text"}, entry{"two", "list"}), false},
		{"what only AddressSanitizer collects", file(entry{"f", ".text"}, entry{"one.12", "list"}, entry{"two", "list"}, entry{"x", "asan_globals"}), true},
		{"another list", file(entry{"f", ".text"}, entry{"one.12", "list"}, entry{"two", "other"}), false},
	} {
		if same := slices.Equal(collected(was), collected(c.is)); same != c.same {
			t.Errorf("%s: same is %v", c.name, same)
		}
	}
}
