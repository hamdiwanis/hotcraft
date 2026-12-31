package e2e

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// unrun waits for hotcraft to say which functions didn't run since the last
// patch. seen is how often it has said such a thing before.
func (a *app) unrun(seen int, want string) {
	a.t.Helper()
	a.poll("the hint about "+want, func() bool { return len(a.snapshot(&a.idle)) > seen })
	if got := a.snapshot(&a.idle)[seen]; !strings.HasPrefix(got, "hcc · "+want) {
		a.t.Errorf("hotcraft said %q, want %q", got, want)
	}
}

func TestUnrun(t *testing.T) {
	t.Parallel()
	a := build(t, "unrun")
	a.env = []string{"TMPDIR=" + temporary(t)}
	a.start("", nil)
	pid := a.next().num("pid")
	events := a.follow(a.dir)

	a.patched(a.edit("main.cpp", "colour = 1;", "colour = 2;", "twice(3)", "twice(4)"), "step(), theme()")
	a.unrun(0, "not run since the patch: theme(). If it only runs at startup, a restart is needed: type hcc restart")
	a.want(a.next(), "colour", "1", "points", "9")
	if e := events.next("not_run"); !slices.Equal(e.Functions, []string{"theme()"}) {
		t.Errorf("event %+v", e.Event)
	}
	a.says("status", "patched since it started: theme(), step()\n", "not run yet: theme()\n")

	// Each file has its own copy of shade(). One of them runs.
	a.patched(a.edit("shared.h", "return 10;", "return 20;"), "shade()")
	a.patched(a.edit("main.cpp", "clicks += pressed();", "clicks += 1000 * pressed();"), "click()")
	a.unrun(1, "not run since the patch: click().")
	a.want(a.next(), "shade", "20", "clicks", "0")
	a.says("status", "not run yet: theme(), click()\n")

	// A call takes both back, once they were made.
	a.edit("main.cpp", "colour = 2;", "colour = 1;")
	a.unrun(2, "not run since the patch: theme().")
	a.edit("main.cpp", "void bonus(int by) { points += by; }", "int bonus(int by) { points += by; return by; }", "colour = 1;", "colour = 3;")
	a.unrun(3, "not run since the patch: ")
	if got := a.snapshot(&a.idle)[3]; !strings.Contains(got, "bonus(int)") || !strings.Contains(got, "click()") || !strings.Contains(got, "theme()") || strings.Contains(got, "step()") {
		t.Errorf("hotcraft said %q", got)
	}
	syscall.Kill(pid, syscall.SIGUSR1)
	a.poll("the button", func() bool { return a.next()["clicks"] == "21000" })
	a.poll("the status without click()", func() bool {
		out, err := a.hcc("status")
		return err == nil && strings.Contains(out, "not run yet: theme()\n")
	})
}

func TestUnrunAfterAll(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "unrun")
	pid := a.next().num("pid")
	a.patched(a.edit("main.cpp", "clicks += pressed();", "clicks += 1000 * pressed();"), "click()")
	a.unrun(0, "not run since the patch: click(). If it only runs at startup, a restart is needed: type hcc restart")
	syscall.Kill(pid, syscall.SIGUSR1)
	a.unrun(1, "now it ran: click()")

	a.patched(a.edit("main.cpp", "colour = 1;", "colour = 2;"), "theme()")
	a.unrun(2, "not run since the patch: theme(). ")
	from := len(a.snapshot(&a.idle))
	a.restart()
	time.Sleep(2500 * time.Millisecond)
	if got := a.snapshot(&a.idle)[from:]; len(got) > 0 {
		t.Errorf("the new program has no patches, but: %q", got)
	}
	a.want(a.next(), "colour", "2")
}

// TestUnrunThread changes a function that a thread is in for good. What hcc says
// about that is the only message about it.
func TestUnrunThread(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, old, new, says, unrun string }{
		{"goes on with its old code", "worker() {\n", "worker() {\n\tclicks = 0;\n", "still running its old code: worker()", "theme(), worker()"},
		{"moves to the new code", "usleep(1000)", "usleep(1500)", "moved the running loop of worker() to the new code", "theme()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := startProgram(t, "unrun")
			said := a.edit("main.cpp", c.old, c.new, "colour = 1;", "colour = 2;")
			a.patched(said, "theme()", "worker()")
			a.poll("a word about worker()", func() bool {
				return strings.Contains(strings.Join(append(a.snapshot(&a.notes), said), "\n"), c.says)
			})
			a.unrun(0, "not run since the patch: theme(). ")
			time.Sleep(2500 * time.Millisecond)
			if got := a.snapshot(&a.idle); len(got) > 1 {
				t.Errorf("hotcraft said %q", got[1:])
			}
			a.says("status", "not run yet: "+c.unrun+"\n")
		})
	}
}

// TestUnrunStopped has a program that can't answer.
func TestUnrunStopped(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "unrun")
	pid := a.next().num("pid")
	for n := 1; ; n++ {
		a.patched(a.edit("main.cpp", "colour = "+itoa(n)+";", "colour = "+itoa(n+1)+";"), "theme()")
		a.says("status", "not run yet: theme()\n")
		syscall.Kill(pid, syscall.SIGSTOP)
		time.Sleep(2 * time.Second)
		late := len(a.snapshot(&a.idle)) >= n
		if !late {
			a.says("status", "  stopped by a signal or a debugger", "not run yet: theme()\n")
		}
		syscall.Kill(pid, syscall.SIGCONT)
		a.unrun(n-1, "not run since the patch: theme().")
		if !late {
			break
		} else if n == 10 {
			t.Fatal("the program was always stopped too late")
		}
	}
}

// TestUnrunInlined changes a function that the compiler also copied into its
// caller, and only the copy runs.
func TestUnrunInlined(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "unrun")
	a.patched(a.edit("main.cpp", "return x + 1;", "return x + 2;", "colour = 1;", "colour = 2;"), "bias(int)", "step()", "theme()", "*")
	a.want(a.next(), "points", "8")
	a.unrun(0, "not run since the patch: theme(). ")
}

// TestUnrunOptimised has a function whose copy in a caller runs.
func TestUnrunOptimised(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "unrun", func(string) []string { return []string{"-g", "-O2"} })
	a.start("", nil)
	a.patched(a.edit("main.cpp", "x * 2 + none", "x * 3 + none", "colour = 1;", "colour = 2;"), "step()", "theme()", "twice(int)")
	a.want(a.next(), "points", "10")
	a.unrun(0, "not run since the patch: theme(). ")

	a.patched(a.edit("other.cpp", "1 + shade()", "2 + shade()"), "pressed()")
	a.unrun(1, "not run since the patch: pressed(). ")
	a.switched("deoptimize", "other.cpp") // the source is the same as before
	time.Sleep(2500 * time.Millisecond)
	a.switched("optimize", "other.cpp")
	time.Sleep(2500 * time.Millisecond)
	a.says("status", "not run yet: theme(), pressed()\n")
	syscall.Kill(a.next().num("pid"), syscall.SIGUSR1)
	a.poll("the status without pressed()", func() bool {
		out, err := a.hcc("status")
		return err == nil && strings.Contains(out, "not run yet: theme()\n")
	})
	if got := a.snapshot(&a.idle); len(got) > 2 {
		t.Errorf("hotcraft said %q", got[2:])
	}
}

// TestUnrunLoop has a loop that goes on in the new code of a function that
// nothing calls.
func TestUnrunLoop(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.c", ballC)
	a.moves("main.c", "ball.x += 2.0f", "ball.x += 5.0f")
	time.Sleep(2500 * time.Millisecond)
	if out, err := a.hcc("status"); err != nil || strings.Contains(out, "not run yet") || len(a.snapshot(&a.idle)) > 0 {
		t.Errorf("%v, %q\n%s", err, a.snapshot(&a.idle), out)
	}
}

func TestUnrunLibrary(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.loads(true)
	a.patched(a.edit("engine.cpp", "engine_press() { return 1; }", "engine_press() { return 2; }"), "engine_press()")
	a.unrun(0, "not run since the patch: engine_press(). ")
	a.touch("press")
	a.unrun(1, "now it ran: engine_press()")
	a.patched(a.edit("plugin.cpp", "plugin_press() { return 10; }", "plugin_press() { return 20; }"), "plugin_press")
	a.unrun(2, "not run since the patch: plugin_press. ")

	// Nothing waits for a function that is gone.
	a.loads(false)
	a.patched(a.edit("engine.cpp", "engine_press() { return 2; }", "engine_press() { return 3; }"), "engine_press()")
	a.unrun(3, "not run since the patch: engine_press(). ")
	a.touch("press")
	a.unrun(4, "now it ran: engine_press()")
	a.want(a.next(), "pressed", "15") // 2 + 10 + 3

	a.loadsPatched("plugin_press")
	a.unrun(5, "not run since the patch: plugin_press. ")
	a.touch("press")
	a.unrun(6, "now it ran: plugin_press")
	a.want(a.next(), "pressed", "38")
}
