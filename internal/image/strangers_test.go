package image

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestStrangers(t *testing.T) {
	dir := t.TempDir()
	cc := func(out, code string, args ...string) string {
		out = filepath.Join(dir, out)
		if err := os.WriteFile(out+".c", []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), append(args, "-o", out, out+".c")...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		return out
	}
	shared, app := []string{"-shared", "-fPIC"}, []string{"-rdynamic"}
	name := "step"
	if runtime.GOOS == "darwin" {
		shared, app, name = append(shared, "-undefined", "dynamic_lookup"), nil, "_step"
	}
	user := cc("user.so", "int step(int); int engine(void) { return step(1); }", shared...)
	other := cc("other.so", "int engine(void) { return 1; }", shared...)
	if !Imports(user, name) || Imports(other, name) || !Imports(filepath.Join(dir, "missing.so"), name) {
		t.Errorf("%v, %v and %v", Imports(user, name), Imports(other, name), Imports(filepath.Join(dir, "missing.so"), name))
	}

	const code = "int step(int n) { return n; } int (*hook)(int) = step; static int zeros[100000]; int main(void) { return zeros[hook(1)]; }"
	im, err := Open(cc("app", code, app...))
	if err != nil {
		t.Fatal(err)
	}
	in := func(list []Part, at uint64) bool {
		return slices.ContainsFunc(list, func(p Part) bool { return p.holds(at) })
	}
	step, hook := im.Globals[name], im.Globals[name[:len(name)-4]+"hook"]
	if !im.Library.Names[name] || im.Loads || !in(im.Text, step.Addr) || in(im.Data, step.Addr) || !in(im.Data, hook.Addr) || in(im.Text, hook.Addr) {
		t.Errorf("exports %v, loads %v, step %x, hook %x", im.Library.Names, im.Loads, step.Addr, hook.Addr)
	}
	loader := []string{"-ldl"}
	if runtime.GOOS == "darwin" {
		loader = nil
	}
	if im, err := Open(cc("loader", "void *dlopen(const char *, int); int main(void) { return dlopen(\"x\", 1) != 0; }", loader...)); err != nil || !im.Loads {
		t.Errorf("a program with dlopen: %v", err)
	}
}
