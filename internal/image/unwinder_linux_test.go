package image

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnwinderOf(t *testing.T) {
	t.Parallel()
	const throws = "struct Tidy { ~Tidy(); }; Tidy::~Tidy() {} void f() { throw 1; } int main() { try { Tidy t; f(); } catch (int) {} }"
	const plain = "int main() {}"
	static := []string{"-static-libgcc", "-static-libstdc++"}
	for _, c := range []struct {
		name, text       string
		flags, strip     []string
		own, found, lent bool
	}{
		{name: "none", text: plain},
		{name: "shared", text: throws},
		{name: "static", text: throws, flags: static, own: true, found: true},
		{name: "exported", text: throws, flags: slices.Concat([]string{"-rdynamic"}, static), own: true, found: true, lent: true},
		{name: "only libgcc", text: throws, flags: static[:1], own: true, found: true},
		{name: "without the name", text: throws, flags: static, strip: []string{"-N", "__register_frame"}, own: true},
		{name: "stripped", text: throws, flags: static, strip: []string{"-s"}, own: true},
		{name: "only libgcc, stripped", text: throws, flags: static[:1], strip: []string{"-s"}, own: true},
		{name: "stripped and plain", text: "extern \"C\" int dl_iterate_phdr(void *, void *); int main() { return dl_iterate_phdr(0, 0); }", strip: []string{"-s"}},
		{name: "stripped and shared", text: throws, strip: []string{"-s"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out := filepath.Join(t.TempDir(), "app")
			run := func(cmd *exec.Cmd) {
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, b)
				}
			}
			cmd := exec.Command("c++", slices.Concat(c.flags, []string{"-x", "c++", "-", "-o", out})...)
			cmd.Stdin = strings.NewReader(c.text)
			run(cmd)
			if c.strip != nil {
				run(exec.Command("strip", slices.Concat(c.strip, []string{out})...))
			}
			u := UnwinderOf(out)
			if (u != nil) != c.own {
				t.Fatalf("got %+v, want its own: %v", u, c.own)
			}
			if u != nil && (u.Register != 0) != c.found || u != nil && u.Lent != c.lent {
				t.Errorf("got %+v, want found %v, lent %v", u, c.found, c.lent)
			}
		})
	}
}
