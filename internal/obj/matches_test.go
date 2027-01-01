package obj

import "testing"

func TestMatchesARMPadding(t *testing.T) {
	const (
		nop  = 0xd503201f
		add  = 0x91000400 // add x0, x0, #1
		add2 = 0x91000800
		ret  = 0xd65f03c0
		call = 0x94000000
	)
	back := func(n uint32) uint32 { return 0x54000001 | (-n&0x7ffff)<<5 } // b.ne, n instructions back
	over := func(n uint32) uint32 { return 0xb4000000 | n<<5 }            // cbz x0
	words := func(list ...uint32) (b []byte) {
		for _, w := range list {
			b = le.AppendUint32(b, w)
		}
		return b
	}
	a := &Atom{Data: words(over(4), nop, add, back(1), call, ret), Relocs: []Reloc{{Off: 16}}}
	for name, c := range map[string]struct {
		code []byte
		want bool
	}{
		"same":                      {words(over(4), nop, add, back(1), call|64, ret), true},
		"without the nop":           {words(over(3), add, back(1), call|64, ret), true},
		"one more":                  {words(over(5), nop, nop, add, back(1), call|64, ret), true},
		"a jump to the nop":         {words(over(4), nop, add, back(2), call|64, ret), true},
		"a jump that leads further": {words(over(4), add, back(1), call|64, ret), false},
		"a shorter loop":            {words(over(3), add, back(0), call|64, ret), false},
		"another instruction":       {words(over(3), add2, back(1), call|64, ret), false},
		"something behind it":       {words(over(3), add, back(1), call|64, ret, ret), false},
		"cut off":                   {words(over(3), add, back(1), call|64), false},
	} {
		if got := a.Matches(c.code, true); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	type place struct{ at, from, to int }
	for name, c := range map[string]struct {
		code  []byte
		where []place
	}{
		"same":            {words(over(4), nop, add, back(1), call|64, ret), []place{{0, 0, 0}, {4, 4, 4}, {8, 8, 8}, {16, 16, 16}, {20, 20, 20}}},
		"without the nop": {words(over(3), add, back(1), call|64, ret), []place{{0, 0, 0}, {4, 4, 4}, {8, 4, 4}, {16, 12, 12}, {20, 16, 16}}},
		"one more":        {words(over(5), nop, nop, add, back(1), call|64, ret), []place{{0, 0, 0}, {4, 4, 12}, {8, 4, 12}, {16, 20, 20}, {20, 24, 24}}},
	} {
		shifts, is := (&File{arm64: true}).Shifts(a, c.code)
		if !is {
			t.Errorf("%s: other code", name)
		}
		for _, p := range c.where {
			if from, to := Shifted(shifts, p.at, false), Shifted(shifts, p.at, true); from != p.from || to != p.to {
				t.Errorf("%s: what is at %d is from %d to %d, want %d to %d", name, p.at, from, to, p.from, p.to)
			}
		}
	}
	const adrp, load, mov, movk = 0x90000000, 0xf9400001, 0xd2a00000, 0xf2800200
	each := &Atom{Data: words(adrp, load, add, call, nop, add, back(1), ret), Relocs: []Reloc{
		{Kind: TLSDescPage21}, {Off: 4, Kind: TLSDescOff12}, {Off: 8, Kind: TLSDescOff12}, {Off: 12, Kind: TLSDescCall}}}
	for name, c := range map[string]struct {
		code []byte
		want bool
	}{
		"a thread-local at a fixed place":   {words(mov, movk, nop, nop, nop, add, back(1), ret), true},
		"and other padding":                 {words(mov, movk, nop, nop, add, back(1), ret), true},
		"and another instruction behind it": {words(mov, movk, nop, nop, add2, back(1), ret), false},
	} {
		if got := each.Matches(c.code, true); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
