package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// TestOwnUnwinders throws, passes and catches in each mix of the program, a
// library and a plug-in, of which some bring their own copy of the unwinder.
func TestOwnUnwinders(t *testing.T) {
	t.Parallel()
	own := []string{"-static-libgcc", "-static-libstdc++"}
	for name, with := range map[string][3][]string{
		"all":               {own, own, own},
		"program":           {own, nil, nil},
		"libraries":         {nil, own, own},
		"without libstdc++": {own[:1], own[:1], own[:1]},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildTargets(t, "throws", nil,
				target{"libengine.so", []string{"engine.cpp"}, []string{"-fPIC"}, with[1]},
				target{"libplug.so", []string{"plug.cpp"}, []string{"-fPIC"}, with[2]},
				target{"app", []string{"main.cpp"}, nil, append([]string{"-lengine"}, with[0]...)})
			a.killForks()
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
			version := map[string]int{}
			check := func(who string, modules ...string) {
				t.Helper()
				caught, tidied, n := 0, 0, len(modules)
				for _, m := range modules {
					caught += n * n * (1 + 11*version[m])
					tidied += n * n * (1 + version[m])
				}
				a.poll(who+" to have loaded them", func() bool { return a.from(who)["modules"] == itoa(n) })
				a.want(a.from(who), "caught", itoa(caught), "tidied", itoa(tidied))
			}
			change := func(module, file string) {
				t.Helper()
				v := version[module]
				said := a.edit(file, fmt.Sprintf("throw Error{%d}", 1+v), fmt.Sprintf("throw Error{%d}", 2+v), fmt.Sprintf("s->tidied, %d", 1+v), fmt.Sprintf("s->tidied, %d", 2+v), fmt.Sprintf("e.code + %d;", 10*v), fmt.Sprintf("e.code + %d;", 10*v+10))
				a.patched(said, module+"_catches", module+"_passes", module+"_throws")
				version[module]++
			}
			check("main", "app", "engine")
			change("app", "main.cpp")
			check("main", "app", "engine")
			change("engine", "engine.cpp")
			check("main", "app", "engine")

			a.touch("fork")
			check("child", "app", "engine")
			a.touch("load-child")
			check("child", "app", "engine", "plug")
			change("app", "main.cpp")
			check("main", "app", "engine")
			check("child", "app", "engine", "plug")

			a.touch("load")
			check("main", "app", "engine", "plug")
			change("plug", "plug.cpp")
			check("main", "app", "engine", "plug")
			if slices.Contains(with[1], "-static-libstdc++") {
				return // the library runs code while it is loaded
			}
			a.restart()
			check("main", "app", "engine", "plug")
		})
	}
}

func TestOwnUnwinderUnknown(t *testing.T) {
	t.Parallel()
	a := buildTargets(t, "unwinder", nil, target{"app", []string{"main.cpp"}, nil, []string{"-static-libgcc", "-static-libstdc++"}})
	a.sh("strip", "-N", "__register_frame", "app")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	contains(t, a.edit("main.cpp", "x > 1000", "x > 1"), "not patched", "app has its own copy of the code that handles exceptions")
	a.want(a.next(), "caught", "5")
}

// A library without symbols can't be told about new code, if it has its own
// copy of the unwinder.
func TestHiddenUnwinder(t *testing.T) {
	t.Parallel()
	const warning = "libodd.so seems to bring its own exception handling"
	for name, flags := range map[string][]string{"own": {"-static-libgcc"}, "shared": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildTargets(t, "unwinder", nil, target{"app", []string{"main.cpp"}, nil, nil})
			odd := filepath.Join(t.TempDir(), "odd.cpp")
			if err := os.WriteFile(odd, []byte("struct Tidy { ~Tidy(); };\nTidy::~Tidy() {}\nvoid odd(void (*f)()) { Tidy t; f(); throw 1; }\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			a.sh(slices.Concat([]string{env("CXX", "c++"), "-shared", "-fPIC", "-s"}, flags, []string{odd, "-o", "libodd.so"})...)
			a.env = []string{"LD_PRELOAD=" + filepath.Join(a.dir, "libodd.so")}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
			a.patched(a.edit("main.cpp", "return x;", "return x + 1;"), "risky(int)")
			if name == "own" {
				a.waitLog(warning + ": an exception that it throws through patched code would end the program")
			}
			a.patched(a.edit("main.cpp", "return x + 1;", "return x + 2;"), "risky(int)")
			a.want(a.next(), "caught", "7")
			want := 0
			if name == "own" {
				want = 1
			}
			if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), warning); n != want {
				t.Errorf("warned %d times, want %d", n, want)
			}
		})
	}
}

func TestHiddenUnwinderLoadedLater(t *testing.T) {
	t.Parallel()
	a := buildTargets(t, "throws", nil,
		target{"libengine.so", []string{"engine.cpp"}, []string{"-fPIC"}, nil},
		target{"app", []string{"main.cpp"}, nil, []string{"-lengine"}})
	a.sh(env("CXX", "c++"), "-shared", "-fPIC", "-s", "-static-libgcc", "plug.cpp", "-o", "libplug.so")
	a.killForks()
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("main.cpp", "throw Error{1}", "throw Error{2}"), "app_throws")
	from := len(a.snapshot(&a.log))
	a.touch("load")
	a.waitLogFrom(from, "libplug.so seems to bring its own exception handling")
	a.poll("the plug-in", func() bool { return a.next()["modules"] == "3" })
	a.want(a.next(), "caught", "36")
}
