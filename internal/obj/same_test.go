package obj

import (
	"strings"
	"testing"
)

// file makes a file of functions. Each is its code and what it calls.
func file(funcs map[string][2]string) *File {
	f := &File{Defs: map[string]*Sym{}}
	for n, c := range funcs {
		s := &Sym{Name: n, Global: true}
		s.Atom = &Atom{Kind: Text, Data: []byte(c[0]), Size: uint64(len(c[0])), Names: []*Sym{s}}
		for i, to := range strings.Fields(c[1]) {
			s.Atom.Relocs = append(s.Atom.Relocs, Reloc{Off: uint64(i), Sym: &Sym{Name: to}})
		}
		f.Defs[n] = s
		f.Atoms = append(f.Atoms, s.Atom)
	}
	return f
}

func TestSame(t *testing.T) {
	type funcs = map[string][2]string
	base := funcs{"f": {"code", "g h"}, "k": {"more", ""}}
	for _, c := range []struct {
		name  string
		other funcs
		why   string
		pairs int
	}{
		{"equal", funcs{"f": {"code", "g h"}, "k": {"more", ""}}, "", 0},
		{"another stack layout", funcs{"f": {"kode", "h g"}, "k": {"more", ""}}, "", 1},
		{"a handler that can't run", funcs{"f": {"code+", "g h __clang_call_terminate"}, "k": {"more", ""}}, "", 1},
		{"another call", funcs{"f": {"code", "g i"}, "k": {"more", ""}}, "f differs", 0},
		{"one call more", funcs{"f": {"code", "g h i"}, "k": {"more", ""}}, "f differs", 0},
		{"a function less", funcs{"f": {"code", "g h"}}, "only one has k", 0},
		{"a numbered exception table", funcs{"f": {"code", "g h"}, "k": {"more", ""}, "GCC_except_table7": {"table", ""}}, "", 0},
		{"other startup code", funcs{"f": {"code", "g h"}, "k": {"more", ""}, "__cxx_global_var_init.3": {"init", ""}}, "the startup code differs", 0},
	} {
		a, b := file(base), file(c.other)
		pairs, why := Same(a, b)
		if why != c.why || len(pairs) != c.pairs {
			t.Errorf("%s: %q and %d pairs, want %q and %d", c.name, why, len(pairs), c.why, c.pairs)
		}
		if b.Equate(pairs); why == "" && a.Fingerprint(a.Defs["f"].Atom) != b.Fingerprint(b.Defs["f"].Atom) {
			t.Errorf("%s: f still looks changed", c.name)
		}
	}
}

// These don't show in the code.
func TestSameKinds(t *testing.T) {
	for name, change := range map[string]func(f *File, s *Sym){
		"f differs":                  func(_ *File, s *Sym) { s.Hidden = true },
		"f differs ":                 func(_ *File, s *Sym) { s.Weak = true },
		"n differs":                  func(f *File, _ *Sym) { f.Defs["n"].Atom.Size = 8 },
		"more than the code differs": func(f *File, _ *Sym) { f.ExecStack = true },
	} {
		var files [2]*File
		for i := range files {
			files[i] = file(map[string][2]string{"f": {"code", ""}})
			n := &Sym{Name: "n", Atom: &Atom{Kind: BSS, Size: 4}}
			n.Atom.Names = []*Sym{n}
			files[i].Defs["n"] = n
		}
		if _, why := Same(files[0], files[1]); why != "" {
			t.Fatal(why)
		}
		change(files[1], files[1].Defs["f"])
		if _, why := Same(files[0], files[1]); why != strings.TrimSpace(name) {
			t.Errorf("%q, want %q", why, name)
		}
	}
}
