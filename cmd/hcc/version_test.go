package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "hcc")
	for _, tt := range []struct{ flags, want string }{{"", "hcc "}, {"-X main.version=1.2.3", "hcc 1.2.3\n"}} {
		if out, err := exec.Command("go", "build", "-ldflags", tt.flags, "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, arg := range []string{"version", "-version", "--version"} {
			out, err := exec.Command(bin, arg).Output()
			if err != nil || !strings.HasPrefix(string(out), tt.want) || strings.TrimSpace(string(out)) == "hcc" || strings.Contains(string(out), "unknown") {
				t.Errorf("%s with %q: %q, %v", arg, tt.flags, out, err)
			}
		}
	}
}
