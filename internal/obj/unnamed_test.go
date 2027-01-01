package obj

import (
	"slices"
	"strings"
	"testing"
)

// two is a file with a function that uses two lambdas.
func two(first, second string) *File {
	a, b := "_ZZ1fvENK"+first+"clEv", "_ZZ1fvENK"+second+"clEv"
	f := file(map[string][2]string{"_Z1fv": {"calls", a + " " + b}, a: {"one", ""}, b: {"two", "_ZZ" + b[2:] + "E1n"}})
	for i, n := range []string{a, b} {
		f.Defs["_Z1fv"].Atom.Relocs[i].Sym = f.Defs[n]
	}
	return f
}

// The same lambdas with other numbers are the same code.
func TestRenumber(t *testing.T) {
	for _, c := range [][4]string{
		{"UlvE_", "UlvE0_", "UlvE0_", "UlvE1_"},
		{"3$_8", "3$_9", "3$_9", "4$_10"},
	} {
		a, b := two(c[0], c[1]), two(c[2], c[3])
		name := "_ZTSZ1fvE" + c[2]
		s := &Sym{Name: name, Global: true}
		s.Atom = &Atom{Kind: ROData, Data: []byte("*" + name[4:] + "\x00"), Names: []*Sym{s}}
		b.Defs[name], b.Atoms = s, append(b.Atoms, s.Atom)
		body := func(f *File, n string) string { return f.Fingerprint(f.Defs["_ZZ1fvENK"+n+"clEv"].Atom) }
		if body(a, c[1]) == body(b, c[3]) || a.Fingerprint(a.Defs["_Z1fv"].Atom) == b.Fingerprint(b.Defs["_Z1fv"].Atom) {
			t.Errorf("%s: other lambdas look the same", c[0])
		}
		to := map[string]int{}
		types, _ := b.Unnamed()
		for id, u := range types {
			to[id] = u.Number - 1
		}
		if b.Renumber(map[string]int{}) != b {
			t.Errorf("%s: a copy with the same numbers", c[0])
		}
		was := b
		b = b.Renumber(to)
		if body(a, c[1]) != body(b, c[1]) || a.Fingerprint(a.Defs["_Z1fv"].Atom) != b.Fingerprint(b.Defs["_Z1fv"].Atom) {
			t.Errorf("%s: the same lambda looks different", c[0])
		}
		if got, want := string(b.Defs["_ZTSZ1fvE"+c[0]].Atom.Data), "*Z1fvE"+c[0]+"\x00"; got != want || int(b.Defs["_ZTSZ1fvE"+c[0]].Atom.Size) != len(want) {
			t.Errorf("the type is called %q, want %q", got, want)
		}
		if got := b.Current("_ZZ1fvENK" + c[3] + "clEv"); got != "_ZZ1fvENK"+c[1]+"clEv" || b.Defs[got] == nil || b.Compiled() != was {
			t.Errorf("%s is now %s", c[3], got)
		}
		types, _ = b.Unnamed()
		if u := types["Z1fvE"+c[1]]; u == nil || u.Compiled != u.Number+1 || len(u.Bodies) != 1 {
			t.Errorf("%s: %+v", c[1], u)
		}
		b = b.Compiled()
		if fresh := two(c[2], c[3]); b != was || b.Defs["_ZZ1fvENK"+c[3]+"clEv"] == nil || b.Defs[name] != s || string(s.Atom.Data) != "*"+name[4:]+"\x00" ||
			body(b, c[3]) != body(fresh, c[3]) || b.Current(name) != name {
			t.Errorf("%s: the compiler's numbers aren't back", c[0])
		}
	}
}

// What a file refers to is in the copy with other numbers.
func TestRenumberCopies(t *testing.T) {
	f := two("UlvE_", "UlvE0_")
	first, main := f.Defs["_ZZ1fvENKUlvE_clEv"], f.Defs["_Z1fv"].Atom
	first.Atom.at = func(off uint64) (*Atom, uint64) { return main, off }
	f.Frames = map[*Atom][]*Frame{main: {{Func: main, CIE: &Record{}, FDE: &Record{Relocs: []Reloc{{Sym: first}}}}}}
	f.memory = map[string]*Sym{"n": first}
	f.Sections = func() ([]DebugSection, error) {
		return []DebugSection{{Relocs: []DebugReloc{{Sym: first}, {Sym: &Sym{Name: "_ZZ1gvENKUlvE_clEv"}}, {}}}}, nil
	}
	f.Lambdas, f.Places = map[string]Lambda{first.Name: {Line: 3}}, map[string]Place{first.Name: {Line: 3}}
	g := f.Renumber(map[string]int{"Z1fvEUlvE_": 6, "Z1gvEUlvE_": 7})
	const name = "_ZZ1fvENKUlvE5_clEv"
	is, in := g.Defs[name], g.Defs["_Z1fv"].Atom
	if is == nil || is == first || in == main || in.Relocs[0].Sym != is || in.Relocs[1].Sym != g.Defs["_ZZ1fvENKUlvE0_clEv"] || !slices.Contains(g.Atoms, in) || slices.Contains(g.Atoms, main) {
		t.Error("the code refers to the old file")
	}
	if a, off := is.Atom.at(4); a != in || off != 4 {
		t.Error("what comes after an atom is in the old file")
	}
	if fr := g.Frames[in]; len(g.Frames) != 1 || fr[0].Func != in || fr[0].FDE.Relocs[0].Sym != is || g.Memory("n") != is {
		t.Error("the unwind information refers to the old file")
	}
	d, err := g.Sections()
	if err != nil || d[0].Relocs[0].Sym != is || d[0].Relocs[1].Sym.Name != "_ZZ1gvENKUlvE6_clEv" || d[0].Relocs[2].Sym != nil {
		t.Errorf("the debug information refers to the old file: %v", err)
	}
	if g.Lambdas[name].Line != 3 || g.Places[name].Line != 3 || f.Lambdas[name].Line != 0 {
		t.Error("the places in the source are lost")
	}
	if first.Name != "_ZZ1fvENKUlvE_clEv" || main.Relocs[0].Sym != first {
		t.Error("the old file changed")
	}
}

// Pairs of fingerprints are from a compile with other numbers.
func TestEquateRenumbered(t *testing.T) {
	a, b := two("UlvE_", "UlvE0_"), two("UlvE_", "UlvE0_")
	b.Defs["_Z1fv"].Atom.Data = []byte("kalls")
	pairs, why := Same(a, b)
	if len(pairs) != 1 || why != "" {
		t.Fatalf("%d pairs, %s", len(pairs), why)
	}
	normal, fast := two("UlvE3_", "UlvE4_"), two("UlvE3_", "UlvE4_")
	fast.Defs["_Z1fv"].Atom.Data = []byte("kalls")
	fast.Equate(pairs)
	if normal.Fingerprint(normal.Defs["_Z1fv"].Atom) != fast.Fingerprint(fast.Defs["_Z1fv"].Atom) {
		t.Error("f still looks changed")
	}
}

func TestCoroutine(t *testing.T) {
	for n, begins := range map[string]string{
		"_Z1fv.actor":                 "_Z1fv",
		"__Z1fv.resume":               "__Z1fv",
		"_ZZ1fvENKUlvE_clEv.destroy":  "_ZZ1fvENKUlvE_clEv",
		"_Z1fv.cleanup":               "_Z1fv",
		"_Z1fv.noalloc":               "_Z1fv",
		"_Z1fv.resume.constprop.0":    "_Z1fv",
		"f.destroy":                   "f",
		"f.actor.isra.0.constprop.12": "f",
		"_ZZ3lamiENUliE_clEPZZ3lamiENKS_clEiE26_ZZ3lamiENKUliE_clEi.Frame.actor":                      "_ZZ3lamiENKUliE_clEi",
		"_Z5countPZ5countiE15_Z5counti.Frame.destroy":                                                 "_Z5counti",
		"_ZN12_GLOBAL__N_12anEPZNS_2anEiE28_ZN12_GLOBAL__N_12anEi.Frame.actor.part.0":                 "_ZN12_GLOBAL__N_12anEi",
		"_Z3topPZ3topNSt7__cxx1112basic_stringIcEEE41_Z3topNSt7__cxx1112basic_stringIcEE.Frame.actor": "_Z3topNSt7__cxx1112basic_stringIcEE",
	} {
		of, _ := Coroutine(n)
		if of == "" || Begins(of) != begins {
			t.Errorf("%s: %q, %q", n, of, Begins(of))
		}
	}
	for _, n := range strings.Fields("_Z1fv _Z5actorv _Z1fv.cold actor _Z1fv.actor.cold .resume _Z1fv.resumed _Z1fv.part.0") {
		if of, _ := Coroutine(n); of != "" {
			t.Errorf("%s: %q", n, of)
		}
	}
}
