package mangle

import (
	"slices"
	"strings"
	"testing"
)

// Symbols from gcc 11 to 14 and clang 14 to 20, with what they are when each
// number is 9 higher.
var symbols = []struct{ is, as, ids string }{
	{"_ZZ4mainENKUliE_clEi", "_ZZ4mainENKUliE8_clEi", "Z4mainEUliE_"},
	{"_ZZ4mainENK3$_0clEi", "_ZZ4mainENK3$_9clEi", "Z4mainE3$_0"},
	{"_ZZ4mainENK3$_5clEi", "_ZZ4mainENK4$_14clEi", "Z4mainE3$_5"},
	{"_ZNSt9_Any_data9_M_accessI3$_3EERT_v", "_ZNSt9_Any_data9_M_accessI4$_12EERT_v", "3$_3"},
	{"_ZNKUlvE_clEv", "_ZNKUlvE8_clEv", "UlvE_"},
	{"_ZNKL5tableMUliE0_clEi", "_ZNKL5tableMUliE9_clEi", "L5tableMUliE0_"},
	{"_ZNK1S1aMUlvE0_clEv", "_ZNK1S1aMUlvE9_clEv", "1S1aMUlvE0_"},
	{"_ZN2FnC1I2g2MUliE_EET_", "_ZN2FnC1I2g2MUliE8_EET_", "2g2MUliE_"},
	{"_Z3twoI2g2MUliE0_EiT_PS1_P2FnS4_", "_Z3twoI2g2MUliE9_EiT_PS1_P2FnS4_", "2g2MUliE0_"},
	{"_Z3twoI2g3IiEMUliE_EiT_PS1_P2FnS4_", "_Z3twoI2g3IiEMUliE8_EiT_PS1_P2FnS4_", "2g3IiEMUliE_"},
	{"_ZZZ4mainENKUliE_clEiE1n", "_ZZZ4mainENKUliE8_clEiE1n", "Z4mainEUliE_"},
	{"_ZZZ1fiENKUliE_clEiENKUliE1_clEi", "_ZZZ1fiENKUliE8_clEiENKUliE10_clEi", "Z1fiEUliE_ ZNKZ1fiEUliE_clEiEUliE1_"},
	{"_ZNSt14_Function_base13_Base_managerIZ3inliEUliE_E21_M_not_empty_functionIS1_EEbRKT_", "_ZNSt14_Function_base13_Base_managerIZ3inliEUliE8_E21_M_not_empty_functionIS1_EEbRKT_", "Z3inliEUliE_"},
	{"_ZNSt17_Function_handlerIFiiEZN1S1gIdEEiT_EUliE_E10_M_managerERSt9_Any_dataRKS6_St18_Manager_operation", "_ZNSt17_Function_handlerIFiiEZN1S1gIdEEiT_EUliE8_E10_M_managerERSt9_Any_dataRKS6_St18_Manager_operation", "ZN1S1gIdEEiT_EUliE_"},
	{"_ZNSt6ranges14transform_viewINS_11filter_viewINS_8ref_viewISt6vectorIiSaIiEEEEZ4mainEUliE_EEZ4mainEUliE0_E9_IteratorILb0EEC1EPSA_NS8_9_IteratorE", "_ZNSt6ranges14transform_viewINS_11filter_viewINS_8ref_viewISt6vectorIiSaIiEEEEZ4mainEUliE8_EEZ4mainEUliE9_E9_IteratorILb0EEC1EPSA_NS8_9_IteratorE", "Z4mainEUliE_ Z4mainEUliE0_"},
	{"_ZZ4makeiENKUlT_E1_clIiEEDaS_", "_ZZ4makeiENKUlT_E10_clIiEEDaS_", "Z4makeiEUlT_E1_"},
	{"_ZTSZ4mainE3$_9", "_ZTSZ4mainE4$_18", "Z4mainE3$_9"},
	{"__ZZ4mainENK3$_0clEi", "__ZZ4mainENK3$_9clEi", "Z4mainE3$_0"},
	{"_ZN4HoldIZ1fvEUt_E3getEv", "_ZN4HoldIZ1fvEUt8_E3getEv", "Z1fvEUt_"},
	{"_ZN1S2f1ENS_Ut0_E", "_ZN1S2f1ENS_Ut9_E", "1SUt0_"},
	{"_ZZ3lamiENUliE_clEPZZ3lamiENKS_clEiE26_ZZ3lamiENKUliE_clEi.Frame.actor", "_ZZ3lamiENUliE8_clEPZZ3lamiENKS_clEiE27_ZZ3lamiENKUliE8_clEi.Frame.actor", "Z3lamiEUliE_"},
	{"C.0@_ZZ4mainENKUliE_clEi", "C.0@_ZZ4mainENKUliE8_clEi", "Z4mainEUliE_"},
	{"??R<lambda_0>@?0??f@@YAHH@Z@QEBA?A?<auto>@@XZ", "??R<lambda_9>@?0??f@@YAHH@Z@QEBA?A?<auto>@@XZ", "?0??f@@YAHH@Z<lambda_0>"},
	{"??R<lambda_2>@@QEBA?A?<auto>@@H@Z", "??R<lambda_11>@@QEBA?A?<auto>@@H@Z", "<lambda_2>"},
	{"?global@@3V<lambda_2>@@A", "?global@@3V<lambda_11>@@A", "<lambda_2>"},
	{"??R<lambda_1>@?0???R<lambda_0>@?0??m@S@@QEBAHH@Z@QEBA?A?<auto>@@HPEBD@Z@QEBA?A?4@XZ", "??R<lambda_10>@?0???R<lambda_9>@?0??m@S@@QEBAHH@Z@QEBA?A?<auto>@@HPEBD@Z@QEBA?A?4@XZ",
		"?0???R<lambda_0>@?0??m@S@@QEBAHH@Z@QEBA?A?<auto>@@HPEBD@Z<lambda_1> ?0??m@S@@QEBAHH@Z<lambda_0>"},
	{"??$call@V<lambda_0>@?0??m@S@@QEBAHH@Z@H@@YAHV<lambda_0>@?0??m@S@@QEBAHH@Z@H@Z", "??$call@V<lambda_9>@?0??m@S@@QEBAHH@Z@H@@YAHV<lambda_9>@?0??m@S@@QEBAHH@Z@H@Z", "?0??m@S@@QEBAHH@Z<lambda_0>"},
	{"?k@?*???R<lambda_3>@?*??by@@YAHH@Z@QEBA?A?<auto>@@H@Z@4HA", "?k@?*???R<lambda_12>@?*??by@@YAHH@Z@QEBA?A?<auto>@@H@Z@4HA", "?*??by@@YAHH@Z<lambda_3>"},
	{"?k@?1???R<lambda_0>@?0?main@QEBA?A?<auto>@@H@Z@4HA", "?k@?1???R<lambda_9>@?0?main@QEBA?A?<auto>@@H@Z@4HA", "?0?main<lambda_0>"},
	{"?by@@YAHH@Z$catch$1", "?by@@YAHH@Z$catch$1", ""},
	{"_Z4mainv", "_Z4mainv", ""},
	{"_Z5Ultrav", "_Z5Ultrav", ""},
	{"_ZN3Ul_3$x_E", "_ZN3Ul_3$x_E", ""},
	{"c_name", "c_name", ""},
}

func own(u *Unnamed) int { return u.Number }

func TestRename(t *testing.T) {
	for _, c := range symbols {
		s, err := Parse(c.is)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := s.Rename(own); got != c.is {
			t.Errorf("%s became %s", c.is, got)
		}
		if got := s.Rename(func(u *Unnamed) int { return u.Number + 9 }); got != c.as {
			t.Errorf("%s became\n%s, want\n%s", c.is, got, c.as)
		}
		var ids []string
		for _, u := range s.Unnamed() {
			if id := u.ID(own); !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if got := strings.Join(ids, " "); got != c.ids {
			t.Errorf("%s has %s, want %s", c.is, got, c.ids)
		}
	}
}

// Microsoft's compiler has a hash for each lambda.
func TestHash(t *testing.T) {
	const a, b = "65e615be2a453ca0576c979606f46740", "a4618ef15ebbddf67d401626b1008bbb"
	name := func(hash string) string {
		return "??$grow@V<lambda_" + hash + ">@@PEBD_K@?$basic_string@DU?$char_traits@D@std@@V?$allocator@D@2@@std@@AEAAAEAV01@_KV<lambda_" + hash + ">@@PEBD_K@Z"
	}
	s, err := Parse(name(a))
	if err != nil {
		t.Fatal(err)
	}
	o, err := Parse("??R<lambda_" + b + ">@@QEBA@H@Z")
	if err != nil {
		t.Fatal(err)
	}
	if o.Body == nil || len(s.Unnamed()) != 2 {
		t.Fatalf("%+v, %+v", o, s.Unnamed())
	}
	if got := s.Rename(func(*Unnamed) int { return o.Body.Number }); got != name(b) {
		t.Errorf("%s became %s", s.Text, got)
	}
}

// A digit that stands for a name is the same lambda only if that is in the same function.
func TestTwoOfOneName(t *testing.T) {
	const one = "?f@@YAHPEAV<lambda_0>@?0??a@@YAHXZ@PEBV1?0??"
	if s, err := Parse(one + "2@YAHXZ@@Z"); err != nil || len(s.Unnamed()) != 1 {
		t.Errorf("%+v, %v", s, err)
	}
	if s, err := Parse(one + "b@@YAHXZ@@Z"); err == nil {
		t.Errorf("read as %+v", s)
	}
}

func TestBody(t *testing.T) {
	for s, want := range map[string]string{
		"_ZZ4mainENKUliE_clEi":             "Z4mainEUliE_",
		"_ZZ4mainENK3$_0clEi":              "Z4mainE3$_0",
		"_ZZZ1fiENKUliE_clEiENKUliE1_clEi": "ZNKZ1fiEUliE_clEiEUliE1_",
		"_ZZ4makeiENKUlT_E1_clIiEEDaS_":    "Z4makeiEUlT_E1_",
		"_ZZ1fvENKUlvE_clEv.resume":        "Z1fvEUlvE_",
		"_ZZ4mainENUliE_4_FUNEi":           "",
		"_ZZZ4mainENKUliE_clEiE1n":         "",
		"_ZTIZ4mainEUliE_":                 "",

		"??R<lambda_0>@?0??f@@YAHH@Z@QEBA?A?<auto>@@XZ":                    "?0??f@@YAHH@Z<lambda_0>",
		"??$?RH@<lambda_1>@?0??s@S@@SAHP6AXH@ZPEAU2@@Z@QEBA?A?<auto>@@H@Z": "?0??s@S@@SAHP6AXH@ZPEAU2@@Z<lambda_1>",
		"?k@?0???R<lambda_0>@@QEBA@H@Z@4HA":                                "",
		"??_R0?AV<lambda_0>@?0??f@@YAHH@Z@@8":                              "",
	} {
		p, err := Parse(s)
		if err != nil {
			t.Error(err)
			continue
		}
		got := ""
		if p.Body != nil {
			got = p.Body.ID(own)
		}
		if got != want {
			t.Errorf("%s is the body of %q, want %q", s, got, want)
		}
	}
	if p, _ := Parse("_ZZ4mainENKUliE_clEi"); p.In != "_Z4main" {
		t.Errorf("it is in %s", p.In)
	}
}

func TestUnreadable(t *testing.T) {
	for _, s := range []string{"_ZZ4mainENKUliE", "_ZZ4mainENKUliE_clE!", "_ZZ99mainENKUliE_clEi", "_ZZ4mainENKUliE_clES9_"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("%s was read", s)
		}
	}
}

func TestLibrary(t *testing.T) {
	const str = "NSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEE"
	for symbol, want := range map[string]bool{
		"_Z" + str + "10_M_destroyEm":                                                      true,
		"_Z" + str + "12_M_constructIPKcEEvT_S8_St20forward_iterator_tag":                  true,
		"_ZZ" + str + "12_M_constructIPKcEEvT_S8_St20forward_iterator_tagEN6_GuardC2EPS4_": true,
		"_Z" + str + "C2EvQ26is_default_constructible_vIT1_E":                              true,
		"_Z" + str + "C2EOS4_":                                                             true,
		"_ZNSt7__cxx119to_stringEi":                                                        true,
		"_ZStplIcSt11char_traitsIcESaIcEENSt7__cxx1112basic_stringIT_T0_T1_EEPKS5_RKS8_":   true,
		"_ZN9__gnu_cxx11char_traitsIcE6lengthEPKc":                                         true,
		"_ZN9__gnu_cxx12__to_xstringINSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEEEcEET_PFiPT0_mPKS8_P13__va_list_tagEmSB_z": true,
		"_ZNKSt6vectorIiSaIiEE4sizeEv":                                        true,
		"__ZNSt3__16vectorIiNS_9allocatorIiEEE5clearEv":                       true,
		"_ZSt4moveIRiEONSt16remove_referenceIT_E4typeEOS2_":                   true,
		"_ZNKSt6vectorI5ValueSaIS0_EE4sizeEv":                                 false,
		"_ZNKSt6vectorIN2ns5ValueESaIS1_EE4sizeEv":                            false,
		"_ZNKSt6vectorIN12_GLOBAL__N_15ValueESaIS1_EE4sizeEv":                 false,
		"_ZSt4moveIR5TrackEONSt16remove_referenceIT_E4typeEOS3_":              false,
		"_ZNSt8functionIFivEEC2IZ4mainEUlvE_vEEOT_":                           false,
		"_ZSt6invokeIRFivEJEEvOT_DpOT0_":                                      true,
		"_ZSt5applyIXadL_Z3runvEEEvv":                                         false,
		"_ZN5TrackC2ERKNSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEEEi": false,
		"_Z6triplei":                      false,
		"_ZL4deepv":                       false,
		"_Znwm":                           false,
		"_ZN2ns3addEii":                   false,
		"_ZN4deep12_GLOBAL__N_16secretEv": false,
		"_ZNSt7__cxx119to_stringEi.cold":  false,
		"_ZNSt7__cxx119to_string":         false,
		"to_string":                       false,
		"_ZNSt":                           false,
	} {
		if got := Library(symbol); got != want {
			t.Errorf("%s: %v", symbol, got)
		}
	}
}
