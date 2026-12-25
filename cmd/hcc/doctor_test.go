package main

import (
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestHardened(t *testing.T) {
	const directory = "Executable=/a/app\nIdentifier=app\nCodeDirectory v=20500 size=637 flags=%s hashes=9+7 location=embedded\n"
	allow := "[Dict]\n\t[Key] com.apple.security.cs.allow-dyld-environment-variables\n\t[Value]\n\t\t[Bool] true\n"
	validate := "\t[Key] com.apple.security.cs.disable-library-validation\n\t[Value]\n\t\t[Bool] true\n"
	for _, c := range []struct {
		flags, entitlements string
		want                bool
	}{
		{"0x10000(runtime)", "", true},
		{"0x10002(adhoc,runtime)", allow, true},
		{"0x10000(runtime)", allow + validate, false},
		{"0x2(adhoc)", "", false},
		{"0x20002(adhoc,linker-signed)", "", false},
	} {
		if got := hardened(strings.Replace(directory, "%s", c.flags, 1) + c.entitlements); got != c.want {
			t.Errorf("%s with %q: %v", c.flags, c.entitlements, got)
		}
	}
	if hardened("app: code object is not signed at all\n") {
		t.Error("a program without a signature")
	}
}

func TestKinds(t *testing.T) {
	entry := func(source, option string) compdb.Entry {
		return compdb.Entry{Dir: "/p", Source: "/p/" + source, Args: []string{"cc", option, "-c", source, "-o", source + ".o"}}
	}
	got := kinds([]compdb.Entry{entry("a.c", "-DA"), entry("b.c", "-DB='x y'"), entry("c.c", "-DB='x y'"), entry("d.c", "-DB='x y'")})
	first, second, _ := strings.Cut(got, "\n/p/a.c:\n")
	if !strings.HasPrefix(first, "/p/b.c and 2 more:\ncd /p && cc '-DB='\\''x y'\\''' ") || !strings.HasPrefix(second, "cd /p && cc -DA ") {
		t.Error(got)
	}
}
