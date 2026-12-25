package image

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The compiler's own code is known by the file it is from. What follows it
// isn't part of that, although some linkers list it there.
func TestRuntime(t *testing.T) {
	dir := t.TempDir()
	for name, code := range map[string]string{
		"main.c":   "int whole = 5; int ask(void); int main(void) { return ask(); }\n",
		"helper.s": "\t.text\n\tnop\n\t.type helper, %function\nhelper:\n\tnop\n\tnop\n\t.globl ask\n\t.type ask, %function\nask:\n\tnop\n\t.section .note.GNU-stack,\"\",%progbits\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tried := 0
	for _, args := range []string{"", "-no-pie", "-static", "-fuse-ld=lld", "-fuse-ld=gold", "-rtlib=compiler-rt"} {
		out := filepath.Join(dir, "app"+args)
		c := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), append(strings.Fields(args), "-o", out, "helper.s", "main.c")...)
		c.Dir = dir
		if b, err := c.CombinedOutput(); err != nil {
			t.Logf("%s: %s", args, b)
			continue
		}
		tried++
		im, err := Open(out)
		if err != nil {
			t.Fatal(err)
		}
		p, err := im.Parts()
		if err != nil {
			t.Fatal(err)
		}
		in := func(at uint64) bool {
			for _, r := range p.Runtime {
				if at >= r[0] && at < r[1] {
					return true
				}
			}
			return false
		}
		found := 0
		for at, n := range im.Names() {
			switch n {
			case "deregister_tm_clones", "register_tm_clones", "__do_global_dtors_aux", "__do_init", "__do_fini":
				if found++; !in(at) {
					t.Errorf("%q: %s isn't known", args, n)
				}
			case "helper", "ask", "main", "_start", "_init", "_fini":
				if in(at) || in(at-1) && n == "helper" {
					t.Errorf("%q: %s is taken for the compiler's", args, n)
				}
			}
		}
		if found == 0 {
			t.Errorf("%q: nothing of the compiler", args)
		}
	}
	if tried == 0 {
		t.Error("nothing could be linked")
	}
}
