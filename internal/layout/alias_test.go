package layout

import "testing"

func TestOnlyMore(t *testing.T) {
	for _, c := range []struct {
		old, new string
		want     bool
	}{
		{"A is x\tf", "A is x\tf\nB is y\tg", true},
		{"A is x\nB is y", "B is y", true},
		{"A is x\tf", "B is y\tg", false},
		{"A is x\nB is y", "A is x\nC is z", false},
		{"", "A is x", false},
	} {
		if OnlyMore(c.old, c.new) != c.want {
			t.Errorf("%q to %q", c.old, c.new)
		}
	}
}
