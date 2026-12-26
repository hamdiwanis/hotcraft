package mangle

import "testing"

func TestPath(t *testing.T) {
	for _, c := range []struct{ symbol, path string }{
		{"_ZZ4hitsiE1n", "Z::4hitsE::1n"},
		{"_ZZ4hitsiiE1n", "Z::4hitsE::1n"},
		{"__ZZL4hitsiE1n", "Z::4hitsE::1n"},
		{"_ZZN12_GLOBAL__N_14hitsEiE1n", "Z::4hitsE::1n"},
		{"_ZGVZ4hitsiE1n", "GVZ::4hitsE::1n"},
		{"_ZZN2ns4hitsEiE1n", "Z::2ns::4hitsE::1n"},
		{"_ZZN1C4hitsEvE1n", "Z::1C::4hitsE::1n"},
		{"_ZZNK1C4hitsERKS_E1n_0", "Z::1C::4hitsE::1n_0"},
		{"_ZZ4hitsB5cxx11iE1n", "Z::4hitsE::1n"},
		{"_ZZ4hitsIiEvT_E1n", "Z::4hitsIiEE::1n"},
		{"_ZZ4hitsIiElT_S0_E1n", "Z::4hitsIiEE::1n"},
		{"_ZZ4hitsIlEvT_E1n", "Z::4hitsIlEE::1n"},
		{"_ZL1n", "::1n"},
		{"_ZN2ns1nE", "::2ns::1n"},
		{"_Z4hitsi", "::4hits"},
		{"_ZZZ4hitsiENKUlvE_clEvE1n", "ZZ::4hitsE::UlvE_::clE::1n"},
		{"n", ""},
	} {
		if got := Path(c.symbol); got != c.path {
			t.Errorf("%s: %s, want %s", c.symbol, got, c.path)
		}
	}
}
