package mangle

import "testing"

func TestTemporary(t *testing.T) {
	for symbol, want := range map[string]string{
		"_ZGR4DEVS_":              "DEVS",
		"_ZGR4DEVS0_":             "DEVS",
		"__ZGR4devsZZ_":           "_devs",
		"_ZGRL4devs1_":            "_ZL4devs",
		"__ZGRL4devs1_":           "__ZL4devs",
		"_ZGRN2ns4kidsE_":         "_ZN2ns4kidsE",
		"_ZGRN2ns4kidsE1Z_":       "_ZN2ns4kidsE",
		"_ZGRZ1gIiEliE2in0_":      "_ZZ1gIiEliE2in",
		"_ZGRZ4showvE2in_0_":      "_ZZ4showvE2in_0",
		"_ZGRZ4showvE2in_00_":     "_ZZ4showvE2in_0",
		"_ZGVZ4showvE2in":         "",
		"ZGR4devs_":               "",
		"_ZL4devs":                "",
		"_ZGRN12_GLOBAL__N_12inE": "_ZN12_GLOBAL__N_12inE",
	} {
		if got, ok := Temporary(symbol); got != want || ok != (want != "") {
			t.Errorf("%s: %q", symbol, got)
		}
	}
}
