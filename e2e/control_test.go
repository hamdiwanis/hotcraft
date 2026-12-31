package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// hcc runs a command from another terminal, for this program.
func (a *app) hcc(cmd string) (string, error) {
	a.t.Helper()
	return a.hccArgs(cmd, "-pid", itoa(a.cmd.Process.Pid))
}

func (a *app) hccArgs(args ...string) (string, error) {
	c := exec.Command(bin, args...)
	c.Env = append(os.Environ(), a.env...)
	b, err := c.CombinedOutput()
	return string(b), err
}

// notRestarted asks for a restart that needs a build. It waits for the log too,
// as the next edit would take that for its own.
func (a *app) notRestarted(text string) string {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	out, err := a.hcc("restart")
	if err == nil || !strings.Contains(out, text) {
		a.t.Fatalf("hcc restart: %v %s", err, out)
	}
	a.waitLogFrom(from, text)
	return out
}

func (a *app) says(cmd string, texts ...string) {
	a.t.Helper()
	out, err := a.hcc(cmd)
	if err != nil {
		a.t.Errorf("hcc %s: %v", cmd, err)
	}
	for _, s := range texts {
		if !strings.Contains(out, s) {
			a.t.Errorf("hcc %s doesn't say %q: %s", cmd, s, out)
		}
	}
}

func (a *app) status() (st control.Status) {
	a.t.Helper()
	out, err := a.hccArgs("status", "-json", "-pid", itoa(a.cmd.Process.Pid))
	if err := errors.Join(err, json.Unmarshal([]byte(out), &st)); err != nil {
		a.t.Fatalf("%v: %s", err, out)
	}
	return st
}

// restart restarts the program from another terminal, and waits until its own
// has the message too.
func (a *app) restart(texts ...string) {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	a.says("restart", append(texts, "restarted · pid ")...)
	a.waitLogFrom(from, "● restarted")
}

// watch returns a function that waits for the next event of a kind.
func (a *app) watch() func(kind string) control.Event {
	a.t.Helper()
	found, _ := filepath.Glob(filepath.Join(os.TempDir(), "hotcraft-"+itoa(a.cmd.Process.Pid)+"-*", "control"))
	if len(found) != 1 {
		a.t.Fatalf("sockets: %v", found)
	}
	c, err := net.Dial("unix", found[0])
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { c.Close() })
	c.Write([]byte("{\"cmd\":\"watch\"}\n"))
	in := json.NewDecoder(c)
	c.SetReadDeadline(time.Now().Add(wait()))
	var st control.Status
	if err := in.Decode(&st); err != nil || st.State != "running" {
		a.t.Fatalf("status %+v: %v", st, err)
	}
	return func(kind string) control.Event {
		a.t.Helper()
		c.SetReadDeadline(time.Now().Add(wait()))
		for {
			var e control.Event
			if err := in.Decode(&e); err != nil {
				a.t.Fatalf("waiting for %q: %v", kind, err)
			}
			if e.Event == kind {
				return e
			}
			if !slices.Contains([]string{"message", "warning", "compiling"}, e.Event) {
				a.t.Errorf("event %+v before %q", e, kind)
			}
		}
	}
}

func TestWatchEvents(t *testing.T) {
	t.Parallel()
	a := start(t)
	main := filepath.Join(a.dir, "main.cpp")
	next := a.watch()

	a.edit("main.cpp", `"v1"`, `"v2"`, "int total = 1000;", "int total = 5;")
	e := next("patched")
	if strings.Join(e.Functions, " ") != "label()" || strings.Join(e.Kept, " ") != "total" || strings.Join(e.Files, " ") != main || e.Duration == 0 || e.Version != 1 || !strings.HasPrefix(e.Message, "patched label()") {
		t.Errorf("event %+v", e)
	}

	a.edit("main.cpp", `return "v2";`, `return nothing;`)
	e = next("compile_error")
	b, _ := os.ReadFile(main)
	before, _, _ := strings.Cut(string(b), "return nothing;")
	if len(e.Errors) == 0 {
		t.Fatalf("no errors: %+v", e)
	}
	if d := e.Errors[0]; d.File != main || d.Line != strings.Count(before, "\n")+1 || d.Column == 0 || !strings.Contains(d.Message, "nothing") {
		t.Errorf("error %+v", d)
	}
	a.says("status", "last: compile error")

	a.edit("main.cpp", `return nothing;`, `return "v2";`)
	next("unchanged")

	a.edit("app.h", "int a, b;", "int a, b, c;")
	if e = next("refused"); strings.Join(e.Reasons, " ") != "the layout of Pair changed" {
		t.Errorf("event %+v", e)
	}

	a.cmd.Process.Signal(syscall.SIGTERM)
	if e = next("exited"); e.Code == nil || *e.Code != 143 {
		t.Errorf("event %+v", e)
	}
}

// temporary makes a folder in which no other hcc puts its own.
func temporary(t *testing.T) string {
	t.Helper()
	in := ""
	if runtime.GOOS == "darwin" {
		in = "/tmp" // the usual folder leaves little room for the path of a socket
	}
	dir, err := os.MkdirTemp(in, "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type told struct {
	control.Event
	HCC    int
	Status control.Status
}

type watcher struct {
	a     *app
	lines chan told
}

// follow runs "hcc watch".
func (a *app) follow(dirs ...string) watcher {
	a.t.Helper()
	c := exec.Command(bin, append([]string{"watch"}, dirs...)...)
	c.Env = append(os.Environ(), a.env...)
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() {
		c.Process.Kill()
		c.Wait()
	})
	lines := make(chan told, 1000)
	go func() {
		for in := json.NewDecoder(out); ; {
			var w told
			if in.Decode(&w) != nil {
				close(lines)
				return
			}
			lines <- w
		}
	}()
	return watcher{a, lines}
}

// next waits for the next line of a kind.
func (w watcher) next(kind string) told {
	w.a.t.Helper()
	end := time.After(wait())
	for {
		select {
		case l, ok := <-w.lines:
			if !ok {
				w.a.t.Fatalf("hcc watch ended before %q", kind)
			}
			if l.Event.Event == kind {
				return l
			}
		case <-end:
			w.a.t.Fatalf("no %q", kind)
		}
	}
}

func TestWatchCommand(t *testing.T) {
	t.Parallel()
	tmp := temporary(t)
	a := build(t, "app")
	a.env = []string{"TMPDIR=" + tmp}
	link := filepath.Join(tmp, "link")
	os.Symlink(a.dir, link)
	here, elsewhere, all := a.follow(link), a.follow(tmp), a.follow()

	a.start("", nil)
	first := a.next()
	w := here.next("attached")
	pid := w.Status.PID
	if pid == 0 && w.Status.State == "waiting" { // it came before the program
		pid = here.next("watching").PID
	}
	if w.HCC != a.cmd.Process.Pid || pid != first.num("pid") || w.Status.Program != filepath.Join(a.dir, "app") {
		t.Errorf("attached to %+v, pid %d", w, pid)
	}
	all.next("attached")
	mistake := func(d control.Diagnostics) bool {
		return len(d.Errors) > 0 && d.Errors[0].File == filepath.Join(a.dir, "other.cpp")
	}
	a.edit("other.cpp", "return scale(7);", "return nothing(7);")
	if w := here.next("compile_error"); !mistake(w.Diagnostics) || w.HCC != a.cmd.Process.Pid {
		t.Errorf("error %+v", w)
	}

	// The mistake stands while another file is patched, also for a new watcher.
	a.patched(a.edit("util.c", "n++;", "n++; n += 100000;"), "c_next")
	if w := here.next("patched"); !mistake(w.Diagnostics) {
		t.Errorf("patched %+v", w)
	}
	if w := a.follow(link).next("attached"); !mistake(w.Status.Diagnostics) || len(w.Status.Patched) != 1 {
		t.Errorf("attached late %+v", w)
	}
	a.edit("other.cpp", "return nothing(7);", "return scale(7);")
	if w := here.next("unchanged"); len(w.Errors) > 0 {
		t.Errorf("after the fix %+v", w)
	}

	a.cmd.Process.Kill()
	if w := here.next("exited"); w.Code != nil || w.Version != 1 || w.Time == "" {
		t.Errorf("killed %+v", w)
	}
	syscall.Kill(first.num("pid"), syscall.SIGKILL)
	<-a.done
	a.sh("sh", "build.sh")
	a.start("", nil)
	if w := here.next("attached"); w.HCC != a.cmd.Process.Pid {
		t.Errorf("attached again to %+v", w)
	}
	syscall.Kill(a.cmd.Process.Pid, syscall.SIGTERM)
	if w := here.next("exited"); w.Code == nil {
		t.Errorf("exited %+v", w)
	}
	all.next("exited")
	if n := len(elsewhere.lines); n > 0 {
		t.Errorf("%d lines about a program from another folder", n)
	}
}

// An editor that crashes can't stop it.
func TestWatchEndsWithParent(t *testing.T) {
	t.Parallel()
	c := exec.Command("sh", "-c", `"$0" watch & echo $!; wait`, bin)
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	fmt.Fscan(out, &pid)
	watch, _ := os.FindProcess(pid)
	t.Cleanup(func() { watch.Kill() })
	time.Sleep(time.Second)
	c.Process.Kill()
	c.Process.Wait()
	ended := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, out)
		ended <- err
	}()
	select {
	case <-ended:
	case <-time.After(wait()):
		t.Error("it still runs")
	}
}

// The order in which an editor hears about a restart and a crash.
func TestRestartEvents(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	next := a.watch()
	first := a.next().num("pid")

	a.edit("app.h", "int a, b;", "int a, b, c;")
	if e := next("restarting"); strings.Join(e.Reasons, " ") != "the layout of Pair changed" {
		t.Errorf("event %+v", e)
	}
	next("building")
	if e := next("watching"); e.PID == 0 || e.PID == first || e.Duration == 0 {
		t.Errorf("event %+v", e)
	}

	a.touch("broken")
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "the build failed") {
		t.Errorf("restart said %s", out)
	}
	next("restarting")
	next("building")
	next("error")
	const crash = `static int calls; if (++calls > 200) free((char *)calloc(8, 8) + 8); return "v2";` // in the heap, so it can't go on
	a.edit("main.cpp", `return "v1";`, crash)
	next("patched")
	if e := next("crashed"); e.Signal != damaged {
		t.Errorf("event %+v", e)
	}
	next("waiting")

	a.edit("main.cpp", crash, `return nothing;`)
	next("building")
	next("error")
	next("waiting")
	os.Remove(filepath.Join(a.dir, "broken"))
	a.edit("main.cpp", `return nothing;`, `return nowhere;`)
	next("building")
	if e := next("compile_error"); len(e.Errors) == 0 || e.Errors[0].File != filepath.Join(a.dir, "main.cpp") {
		t.Errorf("event %+v", e)
	}
	next("waiting")
	a.edit("main.cpp", `return nowhere;`, `return "v3";`)
	next("building")
	if e := next("watching"); len(e.Errors) > 0 {
		t.Errorf("event %+v", e)
	}
}

// The same if no build is needed.
func TestRestartEventsAlong(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"TMPDIR=" + temporary(t)}
	a.startBuild()
	events := a.follow(a.dir)
	first := a.next().num("pid")
	want := func(kinds ...string) (last told) {
		t.Helper()
		for _, kind := range kinds {
			for last = range events.lines {
				if k := last.Event.Event; k != "warning" && k != "message" && k != "still_running" && (k != "moved" || kind == k || runtime.GOOS != "darwin") { // clang changes main's calls of label
					break
				}
			}
			if last.Event.Event != kind {
				t.Fatalf("%+v, want %q", last, kind)
			}
		}
		return last
	}
	want("attached")

	a.edit("app.h", "int a, b;", "int a, b, c;")
	if e := want("compiling", "restarting", "watching"); e.PID == 0 || e.PID == first || e.Duration == 0 {
		t.Errorf("event %+v", e)
	}
	if out, err := a.hcc("restart"); err != nil {
		t.Errorf("restart said %s", out)
	}
	want("restarting", "watching")

	const crash = `static int calls; return ++calls > 200 && *(volatile char *)8 ? "" : "v2";`
	a.edit("main.cpp", `return "v1";`, crash)
	if e := want("compiling", "patched", "crashed"); e.Signal != "segmentation fault" || a.status().State != "crashed" {
		t.Errorf("event %+v", e)
	}
	a.edit("main.cpp", crash, `return nothing;`)
	if e := want("compiling", "compile_error"); len(e.Errors) == 0 || a.status().State != "crashed" {
		t.Errorf("event %+v", e)
	}
	const damage = `static int again; if (++again > 200) free((char *)calloc(8, 8) + 8); return "v3";`
	a.edit("main.cpp", `return nothing;`, damage)
	if e := want("compiling", "patched", "continued"); len(e.Functions) != 1 || a.status().State != "running" {
		t.Errorf("event %+v", e)
	}
	want("crashed", "waiting")

	a.edit("main.cpp", damage, `return nowhere;`)
	if e := want("compiling", "compile_error", "waiting"); a.status().State != "waiting" {
		t.Errorf("event %+v", e)
	}
	a.edit("main.cpp", `return nowhere;`, `return "v4";`)
	if e := want("compiling", "watching"); len(e.Errors) > 0 {
		t.Errorf("event %+v", e)
	}
	a.want(a.next(), "label", "v4")
}

// A program that ignores the signal must not outlive the editor or terminal
// that asks for the end.
func TestStopStubborn(t *testing.T) {
	t.Parallel()
	for name, signals := range map[string]int{"asked once": 1, "asked twice": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.env = []string{"STUBBORN=1"}
			a.start("", nil)
			for range signals {
				a.cmd.Process.Signal(syscall.SIGTERM)
				time.Sleep(500 * time.Millisecond)
			}
			a.ends(137)
			waited := strings.Contains(strings.Join(a.snapshot(&a.log), "\n"), "didn't end within")
			if waited != (signals == 1) {
				t.Errorf("waited: %v", waited)
			}
		})
	}
}

// The functions are listed with the place where their source is now.
func TestPatchedPlaces(t *testing.T) {
	t.Parallel()
	a := start(t)
	check := func(file, name, text string) {
		t.Helper()
		b, _ := os.ReadFile(filepath.Join(a.dir, file))
		before, _, ok := strings.Cut(string(b), text)
		if !ok {
			t.Fatalf("no %q in %s", text, file)
		}
		want := control.Function{Name: name, File: filepath.Join(a.dir, file), Line: strings.Count(before, "\n") + 1}
		patched := a.status().Patched
		for i := range patched {
			patched[i].Unrun = false // or not: it may have run by now
		}
		if !slices.Contains(patched, want) {
			t.Errorf("patched %+v, want %+v", patched, want)
		}
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`, "return base + x;", "return base + x * 2;"), "label()", "operator()(int) const", "*")
	check("main.cpp", "label()", "const char *label()")
	if out, _ := a.hccArgs("status", "-json", "-pid", itoa(a.cmd.Process.Pid)); strings.Count(out, `"line":`) != strings.Count(out, `"name":`) {
		t.Errorf("a function has no place: %s", out)
	}
	a.edit("main.cpp", "int extra() {", "\n\nint extra() {", "int step(int x) {", "\n\nint step(int x) {")
	check("main.cpp", "label()", "const char *label()")
	a.patched(a.edit("util.c", "n++;", "n++; n += 100000;"), "c_next")
	check("util.c", "c_next", "int c_next(void)")
	a.edit("other.cpp", "return scale(7);", "return scale(8);", "static int counter", "static int plus(int x) { return x + 1; }\nstatic int counter")
	check("other.cpp", "other_scaled()", "int other_scaled()")
}

func TestStatus(t *testing.T) {
	t.Parallel()
	tmp := temporary(t)
	a, b := build(t, "app"), build(t, "app")
	a.env, b.env = []string{"TMPDIR=" + tmp}, []string{"TMPDIR=" + tmp}
	if out, err := a.hccArgs("status"); err == nil || !strings.Contains(out, "no program runs under hcc") {
		t.Errorf("without a program: %v %s", err, out)
	}

	a.start("", nil)
	pid := a.next()["pid"]
	out, err := a.hccArgs("status")
	if err != nil || !strings.Contains(out, pid+"  "+filepath.Join(a.dir, "app")) || !strings.Contains(out, "patched since it started: nothing") {
		t.Errorf("one program: %v %s", err, out)
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`, "x * 2", "x * 3"), "label()", "*")
	a.says("status", "running", "patched since it started: label(), twice(int)", "memory for patches: 0.0 of 16 MiB for code, 0.0 of 1")

	b.start("", nil)
	out, err = a.hccArgs("restart")
	if err == nil || !strings.Contains(out, "choose one with -pid") || !strings.Contains(out, a.dir) || !strings.Contains(out, b.dir) {
		t.Errorf("two programs: %v %s", err, out)
	}
	if out, _ = a.hccArgs("status"); !strings.Contains(out, a.dir) || !strings.Contains(out, b.dir) {
		t.Errorf("status of two programs: %s", out)
	}
	if out, err = a.hccArgs("status", "-pid", pid); err != nil || strings.Contains(out, b.dir) {
		t.Errorf("status by the program's pid: %v %s", err, out)
	}
	if out, err = a.hccArgs("restart", "-pid", "1"); err == nil || !strings.Contains(out, "no program with pid 1 runs under hcc") {
		t.Errorf("a wrong pid: %v %s", err, out)
	}
	a.want(a.next(), "pid", pid)
}

// TestStatusStopped has a program that can't answer hcc, which waits for it.
func TestStatusStopped(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "app")
	pid := a.next().num("pid")
	a.says("status", "  running · ")
	syscall.Kill(pid, syscall.SIGSTOP)
	a.says("status", "  stopped by a signal or a debugger")
	if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "a signal has stopped the program") {
		t.Errorf("hotcraft said %q", said)
	}
	a.says("status", "  stopped by a signal or a debugger")
	syscall.Kill(pid, syscall.SIGCONT)
	a.waitLog("✓ patched label()")
	a.says("status", "  running · ", "label()")
}

func TestRestartOnDemand(t *testing.T) {
	t.Parallel()
	a := start(t)
	first := a.next()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`, "total += x;", "total += x * 3;"), "step(int)", "label()")
	a.restart("What it had in memory is gone")
	second := a.next()
	a.want(second, "label", "v2")
	if second["pid"] == first["pid"] || second.num("total") != 1000+3*second.num("tick") {
		t.Errorf("before %v, after %v", first, second)
	}
	a.says("status", second["pid"], "patched since it started: nothing")

	// The next save is patched on top of that.
	a.patched(a.edit("util.c", "n++;", "n++; n += 100000;"), "c_next")
	third := a.next()
	a.want(third, "label", "v2", "pid", second["pid"])
	c, _, _ := strings.Cut(third["c"], "/")
	if n, _ := strconv.Atoi(c); third.num("calls") != third.num("tick") || n%100000 != 7000+third.num("tick") {
		t.Errorf("state was lost: %v", third)
	}

	// A refused change comes with the restart.
	if said := a.edit("main.cpp", "int total = 1000;", "int total = atoi(\"5000\");"); !strings.Contains(said, "not patched") {
		t.Errorf("not refused: %s", said)
	}
	a.restart()
	fourth := a.next()
	if fourth.num("total") != 5000+3*fourth.num("tick") {
		t.Errorf("want the new initial value: %v", fourth)
	}
	a.patched(a.edit("other.cpp", "return scale(7);", "return scale(8);"), "other_scaled()")
	a.want(a.next(), "label", "v2", "scaled", "8", "pid", fourth["pid"])
}

// A program that was built by hand meanwhile is a new one.
func TestRestartOtherBuild(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.sh("sh", "build.sh")
	a.restart()
	st := a.next()
	a.want(st, "label", "v2")
	a.patched(a.edit("util.c", "n++;", "n++; n += 100000;"), "c_next")
	a.want(a.next(), "label", "v2", "pid", st["pid"])
}

func TestRestartWithBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	hold := filepath.Join(a.dir, "hold")
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "while [ -e '" + hold + "' ]; do sleep 0.05; done; sh '" + a.dir + "/build.sh'"})
	first := a.next()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.restart()
	second := a.next()
	a.want(second, "label", "v2")
	if second["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", second)
	}

	a.touch("broken")
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "the build failed (exit status 3); the program goes on") {
		t.Errorf("a broken build: %v %s", err, out)
	}
	a.want(a.next(), "pid", second["pid"])
	os.Remove(filepath.Join(a.dir, "broken"))

	// Requests are answered during a build.
	a.touch("hold")
	from := len(a.snapshot(&a.log))
	done := make(chan string)
	go func() {
		out, _ := a.hcc("restart")
		done <- out
	}()
	a.waitLogFrom(from, "building")
	a.says("status", "building, then it restarts", second["pid"])
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "under way") {
		t.Errorf("a second restart: %v %s", err, out)
	}
	os.Remove(hold)
	if out := <-done; !strings.Contains(out, "restarted") {
		t.Errorf("the first restart: %s", out)
	}
	if third := a.next(); third["pid"] == second["pid"] {
		t.Errorf("still the old process: %v", third)
	}

	const crash = `free((void *)8); return "v2";` // it can't go on after that
	from = len(a.snapshot(&a.log))
	a.edit("main.cpp", `return "v2";`, crash)
	a.waitLogFrom(from, "the program crashed (")
	a.says("status", "not running", "last: the program crashed")
}

// The program ignores SIGTERM here, to show that the key itself ends it.
func TestQuitKey(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"without a build", "with a build"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.group, a.env = true, []string{"STUBBORN=1", "SLOWQUIT=1"}
			press := func() { syscall.Kill(-a.cmd.Process.Pid, syscall.SIGQUIT) }
			var flags []string
			if name == "with a build" {
				flags = []string{"-build", "sh '" + a.dir + "/build.sh'"}
				a.env = append(a.env, "HOTCRAFT_RESTART=build")
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), flags)
			st := a.next()
			for range 3 {
				from := len(a.snapshot(&a.log))
				press()
				a.waitLogFrom(from, "● restarted")
				now := a.next()
				if now["pid"] == st["pid"] || now.num("counter") != now.num("tick") {
					t.Errorf("before %v, after %v", st, now)
				}
				st = now
			}
			if flags != nil {
				a.touch("broken")
				from := len(a.snapshot(&a.log))
				press()
				a.waitLogFrom(from, "the build failed (exit status 3); the next save tries again")
				a.says("status", "not running")
				os.Remove(filepath.Join(a.dir, "broken"))
				from = len(a.snapshot(&a.log))
				press()
				a.waitLogFrom(from, "● restarted")
				st = a.next()
			}
			if flags == nil {
				if said := a.edit("other.cpp", "return scale(7);", "extern int nowhere(); return nowhere();"); !strings.Contains(said, "not patched") {
					t.Errorf("not refused: %s", said)
				}
				from := len(a.snapshot(&a.log))
				press()
				a.waitLogFrom(from, "not restarted: build the program again; the next save tries again")
				a.says("status", "not running")
				a.tryEdit("other.cpp", "extern int nowhere(); return nowhere();", "return scale(9);")
				a.waitLogFrom(from, "● restarted")
				st = a.next()
				a.want(st, "scaled", "9")
			}
			for _, l := range a.snapshot(&a.log) {
				if strings.Contains(l, "stopped by") || strings.Contains(l, "crashed") || strings.Contains(l, "didn't end") {
					t.Errorf("hotcraft complains: %s", l)
				}
			}
			syscall.Kill(st.num("pid"), syscall.SIGQUIT)
			a.ends(131)
		})
	}
}
