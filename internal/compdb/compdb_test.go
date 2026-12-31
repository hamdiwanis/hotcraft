package compdb

import (
	"slices"
	"strings"
	"testing"
)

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

func TestOptimised(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"cc", "-c", "a.c"}, ""},
		{[]string{"cc", "-O0", "-c", "a.c"}, ""},
		{[]string{"cc", "-O2", "-c", "a.c"}, "-O2"},
		{[]string{"cc", "-O2", "-g", "-O0", "-c", "a.c"}, ""},
		{[]string{"cc", "-O0", "-O", "-c", "a.c"}, "-O"},
		{[]string{"cc", "-Og", "-c", "a.c"}, "-Og"},
		{[]string{"cc", "-Ofast", "-c", "a.c"}, "-Ofast"},
		{[]string{"cc", "-ObjC", "-Wl,-O1", "-c", "a.c"}, ""},
	} {
		if got := (&Entry{Args: c.args}).Optimised(); got != c.want {
			t.Errorf("%v: %q, want %q", c.args, got, c.want)
		}
	}
}

func TestSplitTypes(t *testing.T) {
	e := Entry{Dir: "/b", Source: "/b/a.c", Args: []string{"cc", "-gsplit-dwarf", "-gsplit-dwarf=single", "-fdebug-types-section", "-gdwarf64", "-femit-struct-debug-baseonly", "-O2", "-c", "a.c"}}
	if got := e.Command("a.o", "a.d"); !slices.Equal(got[:3], []string{"cc", "-O2", "-g"}) {
		t.Errorf("%v", got)
	}
}

func TestUnoptimised(t *testing.T) {
	for args, want := range map[string]string{
		"cc -O2 -c a.c":                         "cc -O2 -c a.c -O0",
		"cc -O2 -D_FORTIFY_SOURCE=2 -c a.c":     "cc -O2 -D_FORTIFY_SOURCE=2 -c a.c -O0 -U_FORTIFY_SOURCE",
		"cc -O2 -Wp,-D_FORTIFY_SOURCE=3 -c a.c": "cc -O2 -Wp,-D_FORTIFY_SOURCE=3 -c a.c -O0 -U_FORTIFY_SOURCE",
	} {
		e := Entry{Source: "a.c", Args: strings.Fields(args)}
		o := e.Unoptimised()
		if got := strings.Join(o.Args, " "); got != want || strings.Join(e.Args, " ") != args {
			t.Errorf("got %q, want %q", got, want)
		}
		if o.Optimised() != "" {
			t.Errorf("%q is still optimised with %s", args, o.Optimised())
		}
	}
}

func TestCounts(t *testing.T) {
	e := Entry{Dir: "/b", Source: "/b/a.c", Args: strings.Fields("cc --coverage -fprofile-arcs -ftest-coverage -fprofile-generate=/tmp -fprofile-instr-generate -fcoverage-mapping -fprofile-use=x -c a.c")}
	if got := e.Command("a.o", "a.d"); !slices.Equal(got[:3], []string{"cc", "-fprofile-use=x", "-g"}) {
		t.Error(got)
	}
}

func TestAsBuilt(t *testing.T) {
	e := Entry{Dir: "/p", Source: "/p/a.c", Args: strings.Fields("cc -DX -fno-merge-constants -c a.c")}
	built := e.AsBuilt()
	if got := strings.Join(built.flags(), " "); got != "cc -DX -fno-merge-constants -g -fno-lto -ffunction-sections -fdata-sections" {
		t.Error(got)
	}
	if !slices.Contains(e.flags(), "-fno-inline") || slices.Contains(e.flags(), "-fno-merge-constants") {
		t.Error("the entry itself was changed")
	}
}

func TestSplits(t *testing.T) {
	for args, want := range map[string]bool{"-g -gsplit-dwarf": true, "-gsplit-dwarf=single -gdwarf-4": true, "-gsplit-dwarf": false, "-gsplit-dwarf -g -g0": false,
		"-g -gsplit-dwarf -gno-split-dwarf": false, "-g": false, "-gsplit-dwarf -ggdb3": true, "-gsplit-dwarf -gno-pubnames": false} {
		if got := (&Entry{Args: strings.Fields("cc " + args + " -c a.c")}).Splits(); got != want {
			t.Errorf("%s: %v", args, got)
		}
	}
}

func TestRepeats(t *testing.T) {
	for args, want := range map[string]bool{"cc -O2 -c a.c": true, "cc -flto -c a.c": false, "cc -flto=thin -c a.c": false, "cc -fno-lto -c a.c": true,
		"cc --coverage -c a.c": false, "cc -fprofile-generate=d -c a.c": false, "cc -fprofile-use -c a.c": true,
		"cc -Wa,--noexecstack,-mbranches-within-32B-boundaries -c a.c": false, "cc -malign-branch=jcc -c a.c": false, "cc -mtls-dialect=gnu2 -c a.c": false, "cc -mtls-dialect=gnu -c a.c": true, "cc -Wa,--noexecstack -c a.c": true} {
		if got := (&Entry{Args: strings.Fields(args)}).Repeats(); got != want {
			t.Errorf("%s: %v", args, got)
		}
	}
}

func TestValuesOfVariables(t *testing.T) {
	for _, args := range [][]string{
		{"env", "-u", "SDKROOT", "NIX_LDFLAGS=hunter2", "PATH=/hunter2", "gcc", "-DA=1", "-c", "a.c"},
		{"/usr/bin/env", "-i", "NIX_LDFLAGS=hunter2", "gcc", "-DA=1", "-c", "a.c"},
		{"cmake", "-E", "env", "NIX_LDFLAGS=hunter2", "ccache", "gcc", "-DA=1", "-c", "a.c"},
		{"gcc", "-D", "NIX_LDFLAGS=1", "-DA=1", "-I", "env", "-c", "a.c"},
	} {
		e := Entry{Dir: "/", Source: "/a.c", Args: args}
		for _, shown := range []string{e.Options(), e.Alone(false, "-DB=2")} {
			if strings.Contains(shown, "hunter2") || !strings.Contains(shown, "NIX_LDFLAGS=") || !strings.Contains(shown, "-DA=1") || !strings.Contains(shown, "gcc") {
				t.Error(shown)
			}
		}
		if slices.Contains(args, "NIX_LDFLAGS=hunter2") && !slices.Contains(e.Command("a.o", "a.d"), "NIX_LDFLAGS=hunter2") {
			t.Error("the compiler doesn't get the value")
		}
	}
}
