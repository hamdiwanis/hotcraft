package session

import "testing"

func TestOnlyReads(t *testing.T) {
	for _, c := range []struct {
		name string
		this bool
		want bool
	}{
		{"_ZNSt6vectorIiSaIiEEC2EmRKiRKS0_", false, true}, // vector(unsigned long, int const&, allocator const&)
		{"_ZNSt6vectorIiSaIiEEC2EmRKiRKS0_", true, false},
		{"_ZSt3maxIiERKT_S2_S2_", true, true},
		{"_ZNKSt4lessIiEclERKiS2_", true, true}, // operator()(int const&, int const&) const
		{"_ZNSt6vectorIiSaIiEE12emplace_backIJRiEEERiDpOT_", false, false},
		{"_Z4swapRiS_", false, false},
		{"_Z4sizeRA4_i", false, false},
		{"_Z3addi", true, true},
		{"_Z3logPKcz", false, false},
		{"_Z5applyPFvPiERKi", false, true},
		{"_Z4moveOi", false, false},
		{"_ZN5Point4growEv", true, false},
		{"_ZNK5Point3lenEv", true, true},
		{"scanf", false, false},
		{"", false, false},
	} {
		if got := onlyReads(c.name, c.this); got != c.want {
			t.Errorf("onlyReads(%q, %v) = %v", c.name, c.this, got)
		}
	}
}

func TestHarmless(t *testing.T) {
	for name, want := range map[string]bool{
		"strlen": true, "memcpy": true, "__memcpy_chk": true, "_platform_strlen": true, "strtok_r": true, "__isoc23_strtol": true,
		"abort": true, "__assert_fail": true, "__assert_rtn": true, "__cxa_throw": true, "_ZSt9terminatev": true, "_ZSt20__throw_out_of_rangePKc": true,
		"_ZNKSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEE4sizeEv": true,
		"printf": false, "malloc": false, "fopen": false, "strange": false, "pthread_mutex_lock": false, "SDL_Delay": false, "_ZNSolsEi": false,
	} {
		if got := harmless(name); got != want {
			t.Errorf("harmless(%q) = %v", name, got)
		}
	}
	for name, want := range map[string]bool{"malloc": true, "_int_free": true, "cfree": true, "__libc_calloc": true, "szone_malloc_should_clear": true, "tiny_free_no_lock": true, "_ZdlPvm": true, "_Znwm": false, "strlen": false} {
		if got := allocator.MatchString(name); got != want {
			t.Errorf("allocator %q: %v", name, got)
		}
	}
	for name, want := range map[string]bool{
		"_ZN5GuardD2Ev": true, "_ZNSt3__16vectorIiNS_9allocatorIiEEED1B8ne180100Ev": true, "_ZN5GuardC2Ev": false, "_ZN5Guard4openEv": false,
	} {
		if got := destructor.MatchString(name); got != want {
			t.Errorf("destructor %q: %v", name, got)
		}
	}
	for name, want := range map[string]bool{
		"_ZNSt6vectorIiSaIiEED1Ev": true, "_ZNSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEED1Ev": true, "_ZNSt3__16vectorIiNS_9allocatorIiEEED1B8ne180100Ev": true,
		"_ZNSt10unique_ptrIiSt14default_deleteIiEED1Ev": true, "_ZNSt10unique_ptrI8_IO_FILE6CloserED1Ev": false,
		"_ZNSt10lock_guardISt5mutexED1Ev": false, "_ZNSt6threadD1Ev": false, "_ZN5GuardD1Ev": false, "_ZNSt14basic_ofstreamIcSt11char_traitsIcEED1Ev": false,
		"_ZNSt8functionIFvvEED1Ev": true, "_ZNSaIcED1Ev": true, "_ZNSt13runtime_errorD1Ev": true,
	} {
		if got := owners.MatchString(name); got != want {
			t.Errorf("owners %q: %v", name, got)
		}
	}
}
