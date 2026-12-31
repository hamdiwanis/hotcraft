package obj

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestAlike(t *testing.T) {
	code := func(text string) []byte {
		b, err := hex.DecodeString(strings.ReplaceAll(text, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	data := []Reloc{{Off: 3, Kind: PCRel32, Sym: &Sym{Name: "s"}, Add: -4}}
	for _, c := range []struct {
		what, ours, linked string
		relocs             []Reloc
		matches, alike     bool
	}{
		{"a jump between two nops", "eb01 90 90 c9 c3", "eb01 90 90 c9 c3", nil, true, true},
		{"a jump past the nops", "eb02 90 90 c9 c3", "eb03 90 90 c9 c3", nil, false, true},
		{"a constant", "b805000000 c3", "b806000000 c3", nil, false, false},
		{"a member", "8b4704 c3", "8b4740 c3", nil, false, false},
		{"a condition", "85c0 7401 90 c3", "85c0 7f01 90 c3", nil, false, false},
		{"a variable through its address, or directly", "488b0500000000 8b00 c3", "8b0510200000 c3", data, false, true},
		{"its member too", "488b0500000000 8b4008 c3", "8b0510200000 c3", data, false, true},
		{"another member behind it", "488b0500000000 8b00 8b4004 c3", "8b0510200000 8b4040 c3", data, false, false},
		{"a jump table", "83f805 c3", "83f807 ffe0", nil, false, true},
	} {
		a := &Atom{Kind: Text, Data: code(c.ours), Relocs: c.relocs}
		linked := code(c.linked)
		if got := a.Matches(linked, false); got != c.matches {
			t.Errorf("%s: Matches %v", c.what, got)
		}
		if got := a.Alike(linked, false, func(uint64) bool { return false }); got != c.alike {
			t.Errorf("%s: Alike %v", c.what, got)
		}
	}
}
