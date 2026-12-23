package compdb

import "testing"

func TestObject(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"cc", "-O0", "-o", "x/a.c.o", "-c", "a.c"}, "/b/x/a.c.o"},
		{[]string{"cc", "-ox.o", "-c", "a.c"}, "/b/x.o"},
		{[]string{"cc", "-c", "a.c", "-o", "/tmp/a.o"}, "/tmp/a.o"},
		{[]string{"cc", "-c", "a.c"}, ""},
		{[]string{"cc", "a.c", "-o", "program"}, ""},
		{[]string{"cc", "-c", "a.c", "-o"}, ""},
	} {
		if got := (&Entry{Dir: "/b", Args: c.args}).Object(); got != c.want {
			t.Errorf("%v: %q, want %q", c.args, got, c.want)
		}
	}
}
