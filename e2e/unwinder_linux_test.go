package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// LLVM's libunwind takes one entry at a time, and libgcc a whole list.
func TestUnwinder(t *testing.T) {
	t.Parallel()
	a := buildTargets(t, "unwinder", []string{"-DRECORDS"},
		target{library("records"), []string{"records.cpp"}, []string{"-fPIC"}, nil},
		target{"app", []string{"main.cpp"}, nil, []string{"-lrecords"}})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("main.cpp", "return x;", "return x + 1;"), "risky(int)")
	st := a.next()
	a.want(st, "caught", "6", "wrong", "0")
	if st.num("entries") < 1 {
		t.Errorf("the unwinder doesn't know the new code: %v", st)
	}
}

func TestUnwinderOfLLVM(t *testing.T) {
	t.Parallel()
	if !strings.Contains(env("CXX", "c++"), "clang") {
		t.Skip("CXX isn't clang")
	}
	c := exec.Command(env("CXX", "c++"), "-stdlib=libc++", "-x", "c++", "-", "-o", os.DevNull)
	c.Stdin = strings.NewReader("#include <string>\nint main() {}")
	if out, err := c.CombinedOutput(); err != nil {
		t.Skipf("clang can't use libc++ here: %v\n%s", err, out)
	}
	a := buildTargets(t, "unwinder", []string{"-stdlib=libc++"},
		target{"app", []string{"main.cpp"}, nil, []string{"-stdlib=libc++"}})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.want(a.next(), "caught", "5")
	a.patched(a.edit("main.cpp", "x > 1000", "x > 1"), "risky(int)")
	a.want(a.next(), "caught", "-1")
}
