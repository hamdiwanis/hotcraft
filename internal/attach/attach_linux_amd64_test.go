package attach

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const loaderPath = "/lib64/ld-linux-x86-64.so.2"

// clears is a function that changes registers which the borrowed thread needs.
func clears() []byte {
	if cpu, _ := os.ReadFile("/proc/cpuinfo"); bytes.Contains(cpu, []byte(" avx ")) {
		return []byte{0xc5, 0xfc, 0x77, 0xc3} // vzeroall; ret
	}
	return []byte{0xc3}
}

// TestShadowStack uses the text that the kernel writes: few machines have
// shadow stacks yet.
func TestShadowStack(t *testing.T) {
	own, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	var rest []string
	for l := range strings.Lines(string(own)) {
		if !strings.HasPrefix(l, "x86_Thread_features:") {
			rest = append(rest, l)
		}
	}
	path := filepath.Join(t.TempDir(), "status")
	for features, want := range map[string]bool{"": false, "shstk ": true, "shstk wrss ": true} {
		text := strings.Join(rest, "") + "x86_Thread_features:\t" + features + "\nx86_Thread_features_locked:\tshstk wrss \n"
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := hasShadow(path); got != want {
			t.Errorf("%q: %v", features, got)
		}
	}
}
