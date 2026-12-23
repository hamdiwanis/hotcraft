package obj

import "testing"

func TestShared(t *testing.T) {
	for s, want := range map[string]bool{
		".rodata":                 true,
		".rodata.str1.1":          true,
		".rodata.cst8":            true,
		".rodata._Z4wordv.str1.8": true, // gcc: first used in word()
		".rodata._Z4wordv.cst16":  true,
		".rodata._ZL5table":       false, // one variable
		".rodata.str":             false, // variables with such names
		".rodata.cst":             false,
		".data.rel.ro.local":      false,
		".rodata._ZZ4mainE4str1":  false,
	} {
		if got := (&Atom{Section: s}).shared(); got != want {
			t.Errorf("%s: %v", s, got)
		}
	}
}
