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

func TestThunksOnArm64(t *testing.T) {
	const add, ret, call = 0x8b100000, 0xd65f03c0, 0x94000000 // add x0, x0, x16
	for _, c := range []struct {
		code []uint32
		ok   bool
	}{
		{[]uint32{ret, ret, add, 0x17fffffd}, true},
		{[]uint32{ret, ret, add, 0x17fffffe}, false}, // to the second instruction
		{[]uint32{ret, ret, add, ret}, false},
		{[]uint32{ret, ret, call, 0x17fffffd}, false},
	} {
		a := &Atom{Kind: Text}
		for _, w := range c.code {
			a.Data = le.AppendUint32(a.Data, w)
		}
		a.Size = uint64(len(a.Data))
		f, behind := &Sym{Name: "_ZN1V1bEv", Atom: a}, &Sym{Name: "_ZTv0_n24_N1V1bEv", Atom: a, Off: 8}
		a.Names = []*Sym{f}
		got, ok := (&File{arm64: true, Defs: map[string]*Sym{f.Name: f, behind.Name: behind}}).Thunks(a)
		if ok != c.ok || ok && got[behind.Name] != string(a.Data[8:12]) {
			t.Errorf("%x: %x %v", c.code, got, ok)
		}
	}
}
