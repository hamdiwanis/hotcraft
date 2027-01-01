package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// switched runs hcc deoptimize or hcc optimize for a file.
func (a *app) switched(cmd, file string) string {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	out, err := a.hccArgs(cmd, "-pid", itoa(a.cmd.Process.Pid), file)
	if a.blind(out) {
		a.t.Skip("hotcraft can't look at the program's stacks here")
	}
	if err != nil {
		a.t.Fatalf("hcc %s %s: %v %s", cmd, file, err, out)
	}
	a.waitLogFrom(from, "hcc ✓ "+file)
	return out
}

func (a *app) notSwitched(cmd, file, why string) {
	a.t.Helper()
	if out, err := a.hccArgs(cmd, "-pid", itoa(a.cmd.Process.Pid), file); err == nil || !strings.Contains(out, why) {
		a.t.Errorf("hcc %s %s: %v %s, want %q", cmd, file, err, out, why)
	}
}

// Clang for arm64 makes one variable of a file's static ones with -O3.
func TestDeoptimizeMerged(t *testing.T) {
	if runtime.GOARCH != "arm64" || !clang(t) {
		t.Skip("only with clang for arm64")
	}
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O3", "-DFLAG=bool"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "how", "fast/fast")
	a.notSwitched("deoptimize", "work.cpp", "keeps the variable counter in another form")
	now := a.next()
	a.want(now, "how", "fast/fast")
	if now["counter"] != now["tick"] {
		t.Errorf("counter is %s in tick %s", now["counter"], now["tick"])
	}
}

func TestDeoptimize(t *testing.T) {
	t.Parallel()
	for _, l := range levels {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			flags := []string{"-g", l, "-DFLAG=bool"}
			if runtime.GOARCH == "arm64" && l == "-O3" && clang(t) {
				flags = append(flags, "-mno-global-merge")
			}
			a := buildWith(t, "opt", func(string) []string { return flags })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			a.want(first, "how", "fast/fast")
			same := func(now state) {
				t.Helper()
				for k, v := range first {
					if k != "tick" && k != "counter" && k != "seen" && k != "how" && now[k] != v {
						t.Errorf("%s is %s, and was %s", k, now[k], v)
					}
				}
				if now["counter"] != now["tick"] {
					t.Errorf("counter is %s in tick %s", now["counter"], now["tick"])
				}
			}

			if out := a.switched("deoptimize", "work.cpp"); !strings.Contains(out, "work.cpp runs without optimisation") {
				t.Errorf("deoptimize said %s", out)
			}
			now := a.next()
			a.want(now, "how", "plain/plain")
			same(now)
			a.says("status", "without optimisation: work.cpp")
			a.notSwitched("deoptimize", "work.cpp", "already")

			a.patched(a.edit("work.cpp", "x * by + (x ^ by) % 3", "x * by + (x ^ by) % 3 + 1000"), "scaled(int, int)")
			now = a.next()
			a.want(now, "scaled", "2035", "how", "plain/plain")
			if now["counter"] != now["tick"] {
				t.Errorf("counter is %s in tick %s", now["counter"], now["tick"])
			}
			a.patched(a.edit("work.h", "clamp(x) * 1", "clamp(x) * 2"), "percent(int)", "other_percent(int)", "*")
			a.want(a.next(), "percent", "100/100", "how", "plain/plain")

			a.switched("optimize", "work.cpp")
			now = a.next()
			a.want(now, "how", "fast/fast", "scaled", "2035", "percent", "100/100")
			if now["counter"] != now["tick"] {
				t.Errorf("counter is %s in tick %s", now["counter"], now["tick"])
			}
			a.notSwitched("optimize", "work.cpp", "usual optimisation")

			a.patched(a.edit("work.cpp", " % 3 + 1000", " % 3"), "scaled", "*")
			a.patched(a.edit("work.h", "clamp(x) * 2", "clamp(x) * 1"), "other_percent(int)", "*")
			now = a.next()
			a.want(now, "how", "fast/fast")
			same(now)

			a.switched("deoptimize", "work.cpp")
			a.switched("optimize", "work.cpp")
			a.switched("deoptimize", "more.cpp")
			now = a.next()
			a.want(now, "how", "fast/fast")
			same(now)
			if now["pid"] != first["pid"] {
				t.Error("the program started again")
			}
		})
	}
}

// Old code that still runs calls functions that work in another way now.
func TestDeoptimizeRunning(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"busy", "often"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, how)
			for _, cmd := range []string{"deoptimize", "optimize"} {
				from := len(a.snapshot(&a.log))
				out, err := a.hccArgs(cmd, "-pid", itoa(a.cmd.Process.Pid), "work.cpp")
				t.Logf("%s: %s", cmd, out)
				want := map[string]string{"deoptimize": "plain/plain", "optimize": "fast/fast"}[cmd]
				if err != nil {
					want = "fast/fast"
					if !a.blind(out) && !strings.Contains(out, "is running, and its old code doesn't go with the new") {
						t.Fatalf("hcc %s: %v %s", cmd, err, out)
					}
				}
				a.want(a.next(), "wrong", "0", "how", want, "scaled", "35")
				if err != nil {
					break
				}
				a.waitLogFrom(from, "hcc ✓ work.cpp")
			}
			said := a.edit("work.cpp", "(x ^ by) % 3;", "(x ^ by) % 5;", "(i ^ 3) % 3", "(i ^ 3) % 5")
			now := a.next()
			if a.want(now, "wrong", "0"); strings.Contains(said, "✓") != (now["scaled"] == "34") {
				t.Errorf("scaled is %s: %s", now["scaled"], said)
			}
		})
	}
}

func TestDeoptimizeErrors(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(name string) []string {
		if name == "main.cpp" {
			return []string{"-g", "-O0"}
		}
		return []string{"-g", "-O2", "-DFLAG=bool"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.notSwitched("deoptimize", "nothing.cpp", "no source file")
	a.notSwitched("deoptimize", "main.cpp", "main.cpp isn't optimised")
	a.notSwitched("optimize", "work.cpp", "usual optimisation")

	if said := a.edit("work.cpp", "int w = 4,", "int w = 4, d = 1,"); !strings.Contains(said, "↻") {
		t.Fatalf("not refused: %s", said)
	}
	a.notSwitched("deoptimize", "work.cpp", "has changes that aren't in the program")
	a.edit("work.cpp", "int w = 4, d = 1,", "int w = 4,")
	a.switched("deoptimize", "work.cpp")
	a.want(a.next(), "how", "plain/plain")

	from := len(a.snapshot(&a.log))
	a.says("restart", "restarted")
	a.waitLogFrom(from, "● restarted")
	a.waitLogFrom(from, "work.cpp: with the usual optimisation again")
	a.want(a.next(), "how", "fast/fast")
	if out, err := a.hcc("status"); err != nil || strings.Contains(out, "without optimisation") {
		t.Errorf("status after a restart: %v %s", err, out)
	}
	a.switched("deoptimize", "work.cpp")
	a.want(a.next(), "how", "plain/plain")
}

// What needs code to set it up can be added to a file that runs without
// optimisation. The optimised code would set it up again.
func TestDeoptimizeNewGlobals(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	const before = "NOINLINE static int range(int x) { return x & 3; }"
	added := func(global, use string) []string {
		return []string{before, global + "\n" + strings.Replace(before, "x & 3", use, 1)}
	}
	if runtime.GOOS == "linux" {
		a.refused(a.edit("work.cpp", added("static thread_local int each = 4;", "x * each++")...), "new thread-local variable in an optimised file: each")
		a.edit("work.cpp", "static thread_local int each = 4;\nNOINLINE static int range(int x) { return x * each++; }", before)
	}
	a.switched("deoptimize", "work.cpp")
	a.patched(a.edit("work.cpp", added("static std::string fresh(getpid() * 0 + 7, 'x');\nstatic thread_local int each = 4;", "(int)fresh.size() + each * 0")...), "range(int)", "*")
	a.want(a.next(), "range", "1000", "how", "plain/plain")
	a.notSwitched("optimize", "work.cpp", "runs at startup changed")
	a.patched(a.edit("work.cpp", "(int)fresh.size() + each * 0", "(int)fresh.size() - 7 + each * 0"), "range(int)", "*")
	a.want(a.next(), "range", "1", "how", "plain/plain")
}

// Such a switch waits for the program's safe moment, and its hooks run.
func TestDeoptimizeInFrame(t *testing.T) {
	t.Parallel()
	options := framesOptions(t)
	a := buildWith(t, "frames", func(name string) []string {
		if name == "other.cpp" {
			return append(options(name), "-O2")
		}
		return options(name)
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	for i, cmd := range []string{"deoptimize", "optimize"} {
		a.switched(cmd, "other.cpp")
		st := a.next()
		a.want(st, "torn", "0")
		a.trace("c_other:" + itoa(1+i) + ":frame;")
		if n := strings.Count(st["trace"], "a_other,b_main:1:frame,"); n != 1+2*i {
			t.Errorf("the hooks ran %d times: %s", n, st["trace"])
		}
		a.patched(a.edit("other.cpp", "return "+itoa(1+i), "return "+itoa(2+i)), "second()", "*")
		a.want(a.next(), "second", itoa(2+i), "torn", "0")
	}

	if err := os.WriteFile(filepath.Join(a.dir, "pause"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.next()
	a.notSwitched("deoptimize", "other.cpp", "waiting for hotcraft_frame()")
	os.Remove(filepath.Join(a.dir, "pause"))
	a.switched("deoptimize", "other.cpp")
	a.want(a.next(), "second", "3", "torn", "0")
}
