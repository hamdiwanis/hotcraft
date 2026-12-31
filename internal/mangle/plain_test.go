package mangle

import "testing"

func TestPlain(t *testing.T) {
	for _, c := range [][2]string{
		{"_ZN12_GLOBAL__N_1L1fEv", "_ZN12_GLOBAL__N_11fEv"},
		{"_ZN12_GLOBAL__N_12InL1yE", "_ZN12_GLOBAL__N_12In1yE"},
		{"_ZN1N12_GLOBAL__N_1L1zE", "_ZN1N12_GLOBAL__N_11zE"},
		{"_ZN12_GLOBAL__N_1L2tfINS_1TEEEiT_", "_ZN12_GLOBAL__N_12tfINS_1TEEEiT_"},
		{"_ZNK12_GLOBAL__N_1L3lamMUliE_clEi", "_ZNK12_GLOBAL__N_13lamMUliE_clEi"},
		{"_ZZN1N12_GLOBAL__N_1L1kEvE4loc2", "_ZZN1N12_GLOBAL__N_11kEvE4loc2"},
		{".text._ZN12_GLOBAL__N_1L1fEv.cold", ".text._ZN12_GLOBAL__N_11fEv.cold"},
		{"_Z1gIXadL_ZN12_GLOBAL__N_1L1fEvEEXadL_ZNS0_L1hEvEEEvv", "_Z1gIXadL_ZN12_GLOBAL__N_11fEvEEXadL_ZNS0_L1hEvEEEvv"},
		{"_ZN12_GLOBAL__N_14FULL1xE", "_ZN12_GLOBAL__N_14FULL1xE"},
		{"_ZN12_GLOBAL__N_11TIL1E2EE1mE", "_ZN12_GLOBAL__N_11TIL1E2EE1mE"},
		{"_ZN1NL2stE", "_ZN1NL2stE"},
		{"_ZL1x", "_ZL1x"},
		{"_ZNSt16coroutine_handleIN30_ZN12_GLOBAL__N_1L1fEv.FrameEE1gEv", "_ZNSt16coroutine_handleIN30_ZN12_GLOBAL__N_1L1fEv.FrameEE1gEv"},
		{"_ZN12_GLOBAL__N_1L", "_ZN12_GLOBAL__N_1L"},
		{"_ZN12_GLOBAL__N_199x", "_ZN12_GLOBAL__N_199x"},
		{"main", "main"},
	} {
		if got := Plain(c[0]); got != c[1] {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
}
