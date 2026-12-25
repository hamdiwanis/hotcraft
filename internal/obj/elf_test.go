package obj

import "testing"

func TestNames(t *testing.T) {
	f := &Atom{Kind: Text, Data: []byte("hash1234code"), Size: 12, Addr: 100}
	entry, inside, section := &Sym{Name: "f", Atom: f, Off: 8}, &Sym{Name: "g", Atom: f, Off: 10}, &Sym{Atom: f}
	name([]*Sym{{}, section, inside, entry})
	if string(f.Lead) != "hash1234" || string(f.Data) != "code" || f.Size != 4 || f.Addr != 108 || f.Name() != "f" || int64(section.Off) != -8 {
		t.Errorf("%+v, section %d", f, int64(section.Off))
	}
	if len(f.Names) != 1 || inside.Off != 2 {
		t.Errorf("%+v, inside %d", f.Names, inside.Off)
	}
}

func TestRegisters(t *testing.T) {
	for name, want := range map[string]bool{
		"_sub_I_00099_1": true, "_sub_D_00099_0": true, "asan.module_ctor": true, "_asan.module_dtor": true, "tsan.module_ctor": true,
		"_sub_I": false, "sub_I_1_2": false, "_GLOBAL__sub_I_main.cpp": false, "module_ctor": false,
	} {
		if instruments(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}

func TestLiteral(t *testing.T) {
	for name, want := range map[string]bool{
		".str": true, ".str.12": true, "_.str": true, "_.str.3": true,
		".str.6171c1e4d14bc7d97b1d2d3bab7f3dbe": false, "str": false, "_ZL4.str": false, "names.str": false,
	} {
		if literal.MatchString(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}
