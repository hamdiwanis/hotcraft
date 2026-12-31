package session

import (
	"slices"
	"testing"
)

func TestPlainEnglish(t *testing.T) {
	for _, c := range [][2][]string{
		{{"A=1", "LANG=de_DE.UTF-8"}, {"A=1", "LANG=de_DE.UTF-8", "LC_MESSAGES=C"}},
		{{"LANG=C", "LC_ALL=de_DE.UTF-8", "LANGUAGE=de"}, {"LANG=C", "LANG=de_DE.UTF-8", "LC_CTYPE=de_DE.UTF-8", "LC_MESSAGES=C"}},
	} {
		if got := plain(c[0]); !slices.Equal(got, c[1]) {
			t.Errorf("%v became %v, want %v", c[0], got, c[1])
		}
	}
}
