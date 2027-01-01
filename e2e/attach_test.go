package e2e

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alone starts a program without hotcraft.
func alone(t *testing.T, program string, args ...string) (*app, *exec.Cmd) {
	t.Helper()
	a := build(t, program)
	return a, a.alone(args...)
}

func (a *app) alone(args ...string) *exec.Cmd {
	t := a.t
	t.Helper()
	if t.Failed() {
		t.FailNow()
	}
	cmd := exec.Command(filepath.Join(a.dir, "app"), args...)
	// Not a StdoutPipe: Wait would close it, and can end while lldb is the program's parent.
	out, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		out.Close()
	})
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			a.mu.Lock()
			a.out = append(a.out, sc.Text())
			a.mu.Unlock()
		}
	}()
	for len(a.snapshot(&a.out)) == 0 {
		time.Sleep(time.Millisecond)
	}
	return cmd
}

// attach runs hotcraft on a program that is running.
func (a *app) attach(cmd *exec.Cmd) {
	a.t.Helper()
	a.log, a.done = nil, make(chan error, 1)
	a.begin(os.Getenv("HOTCRAFT_FAST"), "attach", "-v", "-p", a.dir, strconv.Itoa(cmd.Process.Pid))
}

// detach ends hotcraft the way Ctrl-C does.
func (a *app) detach() {
	a.t.Helper()
	a.cmd.Process.Signal(syscall.SIGINT)
	err := <-a.done
	a.done <- err
	if err != nil {
		a.t.Errorf("hotcraft ended with %v", err)
	}
	a.done = make(chan error, 1) // the program goes on
}

// kill ends hotcraft in a way that it can't notice. The program goes on.
func (a *app) kill() {
	a.done = make(chan error, 1)
	a.cmd.Process.Kill()
}

func TestAttach(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app", "4")
	a.attach(cmd)
	a.waitLog("watching")
	before := a.next()
	if said := a.edit("app.h", "int a, b;", "int a, b, c;"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of") {
		t.Errorf("a new field in the first save: %s", said)
	}
	a.edit("app.h", "int a, b, c;", "int a, b;")
	a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`, "total += x;", "total += 2 * x;"), "step(int)", "label()", "*")
	st := a.next()
	a.want(st, "label", "v2", "pid", strconv.Itoa(cmd.Process.Pid), "calls", st["tick"], "tls", st["tick"], "bad", "0")
	if st.num("total") <= before.num("total") || st.num("total")-1000 <= st.num("tick") {
		t.Errorf("total went from %s to %s at tick %s", before["total"], st["total"], st["tick"])
	}
	if said := a.edit("app.h", "int a, b;", "int a, b, c;"); !strings.Contains(said, "not patched, a restart is needed: build and start the program again\n") || strings.Contains(said, "-build") {
		t.Errorf("a new field: %s", said)
	}
	a.edit("app.h", "int a, b, c;", "int a, b;")
	a.says("status", strconv.Itoa(cmd.Process.Pid), "running", "label()")
	if said, err := a.hcc("restart"); err == nil || !strings.Contains(said, "can't restart it") {
		t.Errorf("hcc restart: %v, %s", err, said)
	}
	a.waitLog("can't restart it")
	a.patched(a.edit("other.cpp", "side * side", "side * side + 1"), "Square::area() const", "*")
	a.want(a.next(), "area", "10", "pid", strconv.Itoa(cmd.Process.Pid), "bad", "0")
	a.says("pause", "paused")
	a.change("main.cpp", `"v2"`, `"v3"`)
	a.waits("main.cpp")
	a.want(a.next(), "label", "v2")
	a.says("patch", "patched label()")
	a.want(a.next(), "label", "v3", "pid", strconv.Itoa(cmd.Process.Pid))
}

// TestAttachEvents is what an editor hears about a program that hcc can't
// restart.
func TestAttachEvents(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app")
	a.env = []string{"TMPDIR=" + temporary(t)}
	editor := a.follow(a.dir)
	a.attach(cmd)
	if st := editor.next("attached").Status; !st.Attached || st.PID != cmd.Process.Pid || st.Program != filepath.Join(a.dir, "app") || st.Build != "" {
		t.Errorf("attached to %+v", st)
	}
	a.waitLog("watching")
	a.edit("app.h", "int a, b;", "int a, b, c;")
	if e := editor.next("refused"); !slices.Contains(e.Reasons, "the layout of Pair changed") {
		t.Errorf("event %+v", e)
	}
	a.edit("app.h", "int a, b, c;", "int a, b;")
	a.edit("other.cpp", "return scale(7);", "return nothing(7);")
	editor.next("compile_error")

	before := a.status()
	if len(before.Errors) == 0 || !before.Attached {
		t.Errorf("status %+v", before)
	}
	for _, ask := range []func(){func() { a.hcc("restart") }, func() { a.cmd.Process.Signal(syscall.SIGQUIT) }} {
		ask()
		for e := editor.next("message"); !strings.Contains(e.Message, "can't restart it"); e = editor.next("message") {
		}
	}
	if after := a.status(); !reflect.DeepEqual(before, after) {
		t.Errorf("status was %+v and is %+v", before, after)
	}
	a.says("status", "hcc didn't start it")
	a.detach()
	if e := editor.next("exited"); e.Code == nil || *e.Code != 0 {
		t.Errorf("event %+v", e)
	}
	a.want(a.next(), "pid", strconv.Itoa(cmd.Process.Pid))
}

// TestAttachNew adds globals and thread-locals to a program that hotcraft
// didn't start.
func TestAttachNew(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "globals")
	a.attach(cmd)
	a.waitLog("watching")
	a.patched(a.edit("main.cpp", "// GLOBALS", "static Track fresh(\"fresh\", 42);\nstatic thread_local int uses = 5;\n// GLOBALS", "value() { return 0; }", "value() { return fresh.n * 10 + (++uses > 5); }"), "value()", "*")
	a.want(a.next(), "value", "421", "pid", strconv.Itoa(cmd.Process.Pid))
	a.refused(a.edit("main.cpp", "// GLOBALS", "static Track more(\"more\", [] { return fresh.n; }());\n// GLOBALS", "fresh.n * 10", "more.n * 100"), "the new global more can't be set up while the program runs: it uses fresh, which the program may be using too")
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{"built fresh"}) {
		t.Errorf("after the refused save: %q", got)
	}
	a.patched(a.edit("main.cpp", "return fresh.n; }()", "return triple(14); }()"), "value()", "*")
	a.want(a.next(), "value", "4201", "pid", strconv.Itoa(cmd.Process.Pid))
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{"built fresh", "built more"}) {
		t.Errorf("%q", got)
	}
}

func TestAttachClosures(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "closures")
	a.attach(cmd)
	a.waitLog("watching")
	c := newClosures(a)
	const one = "\t*to++ = [a](int x) { return x + a + 7001; };\n"
	c.save("one before, in the first save", one, "\t*to++ = [a](int x) { return x - a * 2 + 7005; };\n"+one)
	const before = "7005; };\n"
	c.refused("one less, and a change", "several lambdas changed at once", before+one, before, "x * a + 7002", "x * a * 3 + 7102")
	c.save("one less", before+one, before)
	c.save("a change", "x * a + 7002", "x * a * 3 + 7102")
}

func TestNewFileAttach(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "files")
	a.attach(cmd)
	a.waitLog("watching")
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	a.want(a.counts("extra", 2), "pid", strconv.Itoa(cmd.Process.Pid))
	a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
	a.detach()
	a.counts("extra", 3)
}

// TestAttachBlocked attaches to a program whose threads wait in system calls,
// take signals, and start and end all the time. It must not notice.
func TestAttachBlocked(t *testing.T) { testAttachBlocked(t) }

// The program goes on without its main thread.
func TestAttachBlockedNoMain(t *testing.T) { testAttachBlocked(t, "0", "x") }

func testAttachBlocked(t *testing.T, args ...string) {
	a, cmd := alone(t, "blocked", args...)
	a.attach(cmd)
	a.waitLog("watching")
	counts := []string{"lost", "read", "sem", "poll", "select", "sleep", "recv", "epoll", "sigwait", "semop", "early"}
	was, stuck := map[string]int{}, 0
	if runtime.GOOS == "darwin" { // while lldb attaches, macOS can end calls and lose signals
		var st state
		for stuck = -1; ; stuck = st.num("stuck") { // the program looks for a lost one after 2 s, and again if it stood still that long
			time.Sleep(2500 * time.Millisecond)
			if st = a.next(); st.num("stuck") == stuck {
				break
			}
		}
		for _, c := range counts {
			if was[c] = st.num(c); was[c] > 2 {
				t.Errorf("attaching ended too many calls or lost too many signals: %v", st)
			}
		}
	}
	for i := 1; i <= 5; i++ {
		a.patched(a.edit("blocked.c", fmt.Sprintf("return %d; }\n\nstatic double", i), fmt.Sprintf("return %d; }\n\nstatic double", i+1)), "value")
	}
	a.want(a.next(), "value", "6")
	a.detach()
	st := a.next()
	a.want(st, "value", "6")
	for _, c := range counts {
		if n := st.num(c); n != was[c] {
			t.Errorf("%s=%d, want %d", c, n, was[c])
		}
	}
	st["stuck"] = itoa(st.num("stuck") - stuck)
	checkStuck(t, st)
	if st.num("sent") < 100 {
		t.Errorf("only %s signals sent", st["sent"])
	}
}

// TestAttachSignals attaches while signals come all the time. A debugger that
// lets go of a program at such a moment can leave it stopped, or end it.
func TestAttachSignals(t *testing.T) {
	a, cmd := alone(t, "blocked")
	for i := range 12 {
		if i > 0 {
			cmd.Process.Kill()
			cmd = a.alone()
		}
		a.attach(cmd)
		a.waitLog("watching")
		a.detach()
		if tick := a.next().num("tick"); a.next().num("tick") <= tick {
			t.Fatalf("time %d: the program doesn't go on", i)
		}
	}
}

// TestAttachAgain ends hotcraft and starts it again on the same program.
func TestAttachAgain(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app")
	for range 3 {
		a.attach(cmd)
		a.waitLog("watching")
		a.detach()
	}
	a.attach(cmd)
	a.waitLog("watching")
	pid := a.cmd.Process.Pid
	if out, err := exec.Command(bin, "attach", "-p", a.dir, strconv.Itoa(cmd.Process.Pid)).CombinedOutput(); err == nil ||
		!strings.Contains(string(out), fmt.Sprintf("hcc is already editing this program (pid %d)", pid)) {
		t.Errorf("a second hcc: %v, %s", err, out)
	}
	a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()", "*")
	a.detach()
	st := a.next()
	a.want(st, "label", "v2", "calls", st["tick"], "pid", strconv.Itoa(cmd.Process.Pid))
	a.attach(cmd)
	a.turnedAway(fmt.Sprintf("an hcc that has ended (pid %d) patched it at ", pid), "label()", "start the program again")
	a.want(a.next(), "label", "v2")
}

// TestAttachOften attaches a hundred times. The agent is used again, but not one
// with the code of a library's patch.
func TestAttachOften(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	source := filepath.Join(a.dir, "engine.cpp")
	built, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(source)
	cmd := a.alone(a.dir)
	pid := itoa(cmd.Process.Pid)
	copies, area := 1, "9"
	for i := range 100 {
		a.attach(cmd)
		a.waitLog("watching")
		switch i {
		case 10:
			if said := a.edit("engine.cpp", "struct Square : Shape {", "struct Square : Shape {\n\tint more = 1;"); !strings.Contains(said, "not patched") {
				t.Errorf("a new field: %s", said)
			}
		case 20:
			a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
			area = "10"
		case 21:
			copies = 2
		}
		if i%2 == 0 {
			a.detach()
		} else {
			a.kill()
		}
		a.save(source, string(built))
		if err := os.Chtimes(source, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		maps, _ := os.ReadFile("/proc/" + pid + "/maps")
		agent := `r-xp .*/memfd:hotcraft`
		if runtime.GOOS == "darwin" {
			maps, _ = exec.Command("lsof", "-p", pid).Output()
			agent = `txt .*/agent-\w+\.dylib`
		}
		if n := len(regexp.MustCompile(agent).FindAll(maps, -1)); n != copies {
			t.Fatalf("time %d: %d copies of the agent, want %d", i, n, copies)
		}
	}
	a.want(a.next(), "area", area, "pid", pid)
	a.attach(cmd)
	a.waitLog("watching")
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return 1; }"), "extra()")
	a.want(a.next(), "extra", "1", "area", area, "pid", pid)
}

// TestAttachHooks attaches to programs that use the optional header.
func TestAttachHooks(t *testing.T) {
	t.Parallel()
	for option, place := range map[string]string{"-DFRAMES": "frame", "-DNO_FRAMES": "own"} {
		a := buildWith(t, "frames", framesOptions(t, option))
		cmd := a.alone(a.dir)
		a.attach(cmd)
		a.waitLog("watching")
		a.patched(a.edit("main.cpp", "return 1;", "return 2;"), "first()")
		a.next()
		a.trace("b_main:1:" + place + ",b_main:2:1:first(),c_other:1:" + place + ";")
		a.detach()
		a.want(a.next(), "first", "2", "pid", strconv.Itoa(cmd.Process.Pid))
		a.attach(cmd)
		a.turnedAway("patched it at ", "first()")
	}
}

// TestAttachCarry changes a struct in a program that carries its objects over.
func TestAttachCarry(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "carry", framesOptions(t))
	a.attach(a.alone(a.dir))
	a.waitLog("watching")
	first := a.next()
	a.carried(first, 16)
	if a.unseen(first) {
		return
	}
	a.patched(a.edit("carry.h", "// NEW", "// NEW\n\tint hats[3] = {4, 5, 6};"), "round(int)", "*")
	a.carried(first, 32)
	a.want(a.next(), "hooks", "1", "failed", "0")
}

// Ctrl-C ends hotcraft while the program is stopped, which then goes on.
func TestAttachStopped(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app", "4")
	a.attach(cmd)
	a.waitLog("watching")
	cmd.Process.Signal(syscall.SIGSTOP)
	defer cmd.Process.Signal(syscall.SIGCONT)
	a.change("main.cpp", `"v1"`, `"v2"`)
	a.waitLog("a signal has stopped the program")
	a.detach()
	cmd.Process.Signal(syscall.SIGCONT)
	a.want(a.next(), "label", "v1", "pid", strconv.Itoa(cmd.Process.Pid))
}

// TestAttachLibrary edits the shared libraries of a program that hotcraft didn't
// start.
func TestAttachLibrary(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	source := filepath.Join(a.dir, "engine.cpp")
	built, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(source)
	cmd := a.alone(a.dir)
	a.attach(cmd)
	a.waitLog("watching")
	first, before := a.cmd.Process.Pid, a.next()
	if said := a.edit("engine.cpp", "struct Square : Shape {", "struct Square : Shape {\n\tint more = 1;"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of Square changed") {
		t.Errorf("a new field in the first save: %s", said)
	}
	a.edit("engine.cpp", "struct Square : Shape {\n\tint more = 1;", "struct Square : Shape {")
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1", "counter * 1", "counter * 1 + 100000"), "engine_tick()", "Square::area() const")
	now := a.next()
	a.want(now, "area", "10", "engine", itoa(100500+now.num("tick")), "pid", before["pid"])

	if said := a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"); !strings.Contains(said, "not in the running program now: plugin.cpp") {
		t.Errorf("the plugin isn't loaded: %s", said)
	}
	from := len(a.snapshot(&a.log))
	a.loads(true)
	a.patched(a.waitLogFrom(from, "loaded just now"), "plugin_tick")
	if now = a.next(); now.num("plugin")%10 != 2 {
		t.Errorf("the plugin has its old code: %v", now)
	}
	a.want(now, "ptls", itoa(now.num("plugin")/10-830))

	// It stays in memory, with its patches.
	a.loads(false)
	a.patched(a.edit("plugin.cpp", "return part.size;", "return part.size + 1;"), "plugin_part")
	again := a.loads(true)
	a.want(again, "part", "5")
	if again.num("plugin")%10 != 2 || again.num("plugin") <= now.num("plugin") {
		t.Errorf("the plugin is another one: %v, before %v", again, now)
	}
	a.detach()

	a.save(source, string(built))
	if err := os.Chtimes(source, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	a.attach(cmd)
	why := fmt.Sprintf("an hcc that has ended (pid %d) patched %s at ", first, library("engine"))
	a.waitLog(why)
	if said := a.edit("engine.cpp", "side * side", "side * side + 2"); !strings.Contains(said, "not patched") || !strings.Contains(said, why) {
		t.Errorf("a library that was edited before: %s", said)
	}
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return 1; }"), "extra()")
	a.want(a.next(), "extra", "1", "area", "10", "pid", before["pid"])
}

// TestAttachLibraryHooks has hooks in the libraries of a program that hotcraft
// didn't start, and loads one of them late.
func TestAttachLibraryHooks(t *testing.T) {
	t.Parallel()
	a := buildHeroes(t)
	a.remove("load")
	a.attach(a.alone(a.dir))
	a.waitLog("watching")
	hero := func(in, hooks string) {
		t.Helper()
		st := a.next()
		if want := fmt.Sprintf("3,%s,%s,16,5", st["tick"], hooks); st[in] != want {
			t.Errorf("the hero of %s is %s, want %s", in, st[in], want)
		}
		a.want(st, "torn", "0")
	}
	a.patched(a.edit("shared.h", "pace() { return 1;", "pace() { return 2;"), "pace()")
	hero("engine", "1")
	from := len(a.snapshot(&a.log))
	a.touch("load")
	a.patched(a.waitLogFrom(from, "loaded just now"), "pace()")
	hero("engine", "2")
	hero("app", "2")
}

// The library comes on a thread that isn't the one of hotcraft_frame(), so its
// patch has to wait too. The saves that wait for hcc patch don't go with it.
func TestAttachLibraryPaused(t *testing.T) {
	t.Parallel()
	a := buildLibsWith(t, framesOptions(t)("")...)
	a.rewrite("main.cpp", "#include \"shared.h\"", "#include \"shared.h\"\n#include \"hotcraft.h\"")
	a.rewrite("main.cpp", "\t\tcounter += 1;", "\t\tif (!exists(\"pause\")) hotcraft_frame();\n\t\tcounter += 1;")
	a.rewrite("main.cpp", "std::thread(churn);", "std::thread([] { dlopen(PLUGIN, RTLD_NOW); });")
	a.sh("sh", "build.sh")
	a.attach(a.alone(a.dir))
	a.waitLog("watching")
	a.next()
	a.says("pause", "paused")
	a.change("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.says("patch")
	a.touch("pause")
	a.next()
	a.change("engine.cpp", "counter * 1", "counter * 1 + 100000")
	a.waits("engine.cpp")
	from := len(a.snapshot(&a.log))
	a.touch("churn")
	a.waitLogFrom(from, "a library was loaded without the latest changes. hcc patch brings them in")
	os.Remove(filepath.Join(a.dir, "pause"))
	a.next()
	a.next()
	if st := a.next(); st.num("engine") > 100000 {
		t.Errorf("patched while paused: %v", st)
	}
	a.waits("engine.cpp")
	a.says("patch", "engine_tick()", "plugin_tick")
	if st := a.loads(true); st.num("plugin")%10 != 2 || st.num("engine") < 100000 {
		t.Errorf("not patched: %v", st)
	}
}

const listing = `#define _GNU_SOURCE
#ifdef __APPLE__
#include <mach-o/dyld.h>
#else
#include <link.h>
#endif
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>
static int part(void) { return 1; }
#ifdef __APPLE__
static __thread int listing;
static void in_loader(const struct mach_header *h, intptr_t slide) {
	if (listing) usleep(50);
	(void)h, (void)slide;
}
static void *lists(void *a) {
	for (listing = 1;; usleep(100)) _dyld_register_func_for_add_image(in_loader);
	return a;
}
#else
static int in_loader(struct dl_phdr_info *i, size_t n, void *a) {
	usleep(2000);
	return (void)i, (void)n, (void)a, 1;
}
static void *lists(void *a) {
	for (;; usleep(100)) dl_iterate_phdr(in_loader, 0);
	return a;
}
#endif
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, lists, 0);
	for (int tick = 1;; tick++) {
		printf("tick=%d part=%d\n", tick, part());
		fflush(stdout);
		usleep(10000);
	}
}
`

// A thread of the program nearly always has the loader's lock.
func TestAttachLoaderBusy(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": listing}, func(string) []string { return []string{"-g", "-O0"} })
	a.attach(a.alone())
	a.waitLog("watching")
	for i := 1; i < 6; i++ {
		a.patched(a.edit("main.c", fmt.Sprintf("return %d;", i), fmt.Sprintf("return %d;", i+1)), "part")
		time.Sleep(200 * time.Millisecond) // the agent looks every 100 ms
	}
	a.poll("the last one", func() bool { return a.next()["part"] == "6" })
}

// TestAttachLoop changes main while it runs, in a program that hotcraft didn't
// start.
func TestAttachLoop(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "startup")
	a.attach(cmd)
	a.waitLog("watching")
	a.moves("main.cpp", `"tick=%d word`, `"tock=%d word`)
	a.poll("the new loop", func() bool { return a.next()["tock"] != "" })
	a.ran().ends("\n")
	a.moves("main.cpp", `"tock=%d word`, `"tack=%d word`)
	a.poll("the next one", func() bool { return a.next()["tack"] != "" })
	a.detach()
	if st := a.next(); st["tack"] == "" {
		t.Errorf("without hcc: %v", st)
	}
	a.attach(cmd)
	a.turnedAway("patched it at ", ": main")
}

// TestAttachRan asks what runs in a program that hotcraft didn't start, and
// ends hotcraft meanwhile.
func TestAttachRan(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "ran")
	for range 2 {
		a.attach(cmd)
		a.waitLog("watching")
		r := a.ran()
		a.button()
		if list, said := r.ends("\n"); list != a.listed("1") {
			t.Errorf("got\n%swant\n%s\n%s", list, a.listed("1"), said)
		}
		r = a.ran()
		a.button()
		a.detach()
		if list, said := r.ends("\n"); list != "" || !strings.Contains(said, "hcc ended") {
			t.Errorf("without hcc: %s\n%s", list, said)
		}
		a.want(a.button(), "pid", strconv.Itoa(cmd.Process.Pid), "lives", "3")
	}

	a.attach(cmd)
	a.waitLog("watching")
	a.ran()
	a.cmd.Process.Kill()
	<-a.done
	a.done = make(chan error, 1) // the program goes on
	a.want(a.button(), "pid", strconv.Itoa(cmd.Process.Pid), "lives", "3")
	a.attach(cmd)
	a.turnedAway("counted calls in it for hcc ran at ")
}

// TestAttachKilled kills the hcc that started a program, before and after a
// patch, and attaches another one.
func TestAttachKilled(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	pid := a.next().num("pid")
	program, _ := os.FindProcess(pid)
	t.Cleanup(func() { program.Kill() })
	first := a.cmd.Process.Pid
	a.kill()
	a.next()

	a.attach(&exec.Cmd{Process: program})
	a.waitLog("watching")
	second := a.cmd.Process.Pid
	if a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()", "*"); first == second {
		t.Fatal("the same hcc")
	}
	a.kill()
	a.want(a.next(), "label", "v2", "pid", strconv.Itoa(pid))
	a.attach(&exec.Cmd{Process: program})
	a.turnedAway(fmt.Sprintf("an hcc that has ended (pid %d) patched it at ", second), "label()")
	a.want(a.next(), "label", "v2")

	b := build(t, "app")
	b.start(os.Getenv("HOTCRAFT_FAST"), nil)
	pid = b.next().num("pid")
	b.patched(b.edit("main.cpp", `return "v1"`, `return "v2"`), "label()", "*")
	b.kill()
	killed := b.cmd.Process.Pid
	program, _ = os.FindProcess(pid)
	b.attach(&exec.Cmd{Process: program})
	b.turnedAway(fmt.Sprintf("an hcc that has ended (pid %d) patched it at ", killed), "label()")
	b.want(b.next(), "label", "v2")
}

// Whatever hcc changed, the program goes on without it, and the next hcc knows.
func TestKilledAfter(t *testing.T) {
	t.Parallel()
	plain := func(t *testing.T) *app { return start(t) }
	ball := func(t *testing.T) *app { return startSource(t, "main.c", ballC) }
	optimised := func(t *testing.T) *app {
		a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		return a
	}
	for _, c := range []struct {
		name     string
		start    func(t *testing.T) *app
		do       func(a *app)
		function string // "" if another hcc can take over
		library  string // that it leaves alone then
		is       []string
	}{
		{"restart", plain, func(a *app) { a.restart() }, "", "", []string{"label", "v1"}},
		{"changes", plain, func(a *app) {
			a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
			a.restart()
		}, "label()", "", []string{"label", "v2"}},
		{"loop", ball, func(a *app) { a.moves("main.c", "ball.y += 1.0f", "ball.y = 5") }, "main", "", []string{"y", "5"}},
		{"stays", ball, func(a *app) { a.edit("main.c", "lives = 3", "lives = 4") }, "main", "", []string{"lives", "3"}},
		{"crash", func(t *testing.T) *app { return startProgram(t, "crash") }, func(a *app) {
			a.crashes("a / b", "a / "+zero)
			a.goesOn("a / "+zero, "a / b")
		}, "ratio(", "", nil},
		{"library", func(t *testing.T) *app { return startLibs(t) }, func(a *app) {
			a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
		}, "", library("engine"), []string{"area", "10"}},
		{"closed library", func(t *testing.T) *app { return startLibs(t) }, func(a *app) {
			a.loads(true)
			a.patched(a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"), "plugin_tick")
			a.loads(false)
		}, "", library("plugin"), []string{"area", "9"}},
		{"loaded later", func(t *testing.T) *app { return startLibs(t) }, func(a *app) {
			a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
			a.loadsPatched("plugin_tick")
		}, "", library("plugin"), []string{"area", "9"}},
		{"put back library", optimisedLibs, func(a *app) {
			a.switched("deoptimize", "engine.cpp")
			a.switched("optimize", "engine.cpp")
		}, "", library("engine"), []string{"area", "9"}},
		{"new file", func(t *testing.T) *app { return startProgram(t, "files") }, func(a *app) {
			a.quiet(func() {
				a.write("new.h", newHeader)
				a.write("new.cpp", newFile)
			})
			a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
		}, "extra()", "", nil},
		{"put back", optimised, func(a *app) {
			a.switched("deoptimize", "work.cpp")
			a.switched("optimize", "work.cpp")
		}, "Rect::area()", "", []string{"how", "fast/fast"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := c.start(t)
			a.next()
			c.do(a)
			pid := a.next().num("pid")
			program, _ := os.FindProcess(pid)
			t.Cleanup(func() { program.Kill() })
			killed := a.cmd.Process.Pid
			a.kill()
			time.Sleep(50 * time.Millisecond)
			is := append(c.is, "pid", itoa(pid))
			a.want(a.next(), is...)
			a.attach(&exec.Cmd{Process: program})
			if c.function == "" {
				a.waitLog("watching")
				why := fmt.Sprintf("an hcc that has ended (pid %d) patched %s at ", killed, c.library)
				if c.name == "closed library" {
					a.loads(true)
					if said := a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + 3"); !strings.Contains(said, "not patched") || !strings.Contains(said, why) {
						t.Errorf("a library that was edited before: %s", said)
					}
				} else if c.library != "" {
					a.waitLog(why)
				}
			} else {
				a.turnedAway(fmt.Sprintf("an hcc that has ended (pid %d) patched it at ", killed), c.function)
			}
			a.want(a.next(), is...)
		})
	}
}

// TestAttachOptimised edits an optimised program that hotcraft didn't start.
func TestAttachOptimised(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
	cmd := a.alone()
	a.attach(cmd)
	a.waitLog("watching")
	a.patched(a.edit("work.h", "clamp(x) * 1", "clamp(x) * 2"), "percent(int)", "other_percent(int)", "*")
	a.want(a.next(), "percent", "100/100", "how", "fast/fast")
	a.switched("deoptimize", "work.cpp")
	a.want(a.next(), "percent", "100/100", "how", "plain/plain")
	a.switched("optimize", "work.cpp")
	st := a.next()
	a.want(st, "percent", "100/100", "how", "fast/fast", "counter", st["tick"], "pid", strconv.Itoa(cmd.Process.Pid))
	a.detach()
	a.want(a.next(), "percent", "100/100")
}

// hears waits as the program's parent does. On macOS, that can hear that it has no such
// child, as that is lldb's for a moment.
func hears(cmd *exec.Cmd) error {
	for {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(cmd.Process.Pid, &status, 0, nil)
		if err == syscall.EINTR || err == syscall.ECHILD && runtime.GOOS == "darwin" && syscall.Kill(cmd.Process.Pid, 0) == nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		cmd.Process.Release()
		if err == nil && status.Signaled() {
			return fmt.Errorf("signal: %v", status.Signal())
		}
		return err
	}
}

// TestAttachEnd edits a program until it ends. hotcraft must end too, and the
// program's own parent hears of it.
func TestAttachEnd(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "blocked")
	ended := make(chan error, 1)
	go func() { ended <- hears(cmd) }()
	a.attach(cmd)
	a.waitLog("watching")
	for i := 1; len(a.done) == 0; i++ {
		a.tryEdit("blocked.c", fmt.Sprintf("return %d; }\n\nstatic double", i), fmt.Sprintf("return %d; }\n\nstatic double", i+1))
		if i == 3 {
			time.AfterFunc(100*time.Millisecond, func() { cmd.Process.Signal(syscall.SIGTERM) })
		}
	}
	if err := <-a.done; err != nil {
		t.Errorf("hotcraft ended with %v", err)
	}
	a.done <- nil
	if log := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(log, "the program ended") {
		t.Errorf("hotcraft said %s", log)
	}
	select {
	case err := <-ended:
		if err == nil || err.Error() != "signal: terminated" {
			t.Errorf("the program ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the program's parent doesn't hear of its end")
	}
}

// caught returns which signals the program handles, as the kernel says it.
func caught(t *testing.T, pid int) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		return ""
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	_, after, ok := strings.Cut(string(b), "\nSigCgt:")
	if err != nil || !ok {
		t.Fatalf("no signals in the status of %d: %v", pid, err)
	}
	return strings.Fields(after)[0]
}

func TestAttachCrash(t *testing.T) {
	t.Parallel()
	a := buildCrash(t)
	cmd := a.alone()
	own := caught(t, cmd.Process.Pid)
	a.attach(cmd)
	a.waitLog("watching")
	a.detach()
	a.poll("the agent to take its handlers back", func() bool { return caught(t, cmd.Process.Pid) == own })

	a.attach(cmd)
	a.waitLog("watching")
	before := a.next()
	a.matches(a.crashes("\tcounter++;\n", null+"\tcounter++;\n"), `\(segmentation fault\) in args\(int, .*\) at main\.cpp:\d+, called by main at`)
	a.says("status", "waiting after a crash")
	a.matches(a.goesOn(null, ""), `args\(.*\) runs again`)
	before = a.kept(before)
	a.want(before, "pid", strconv.Itoa(cmd.Process.Pid))
	a.matches(a.crashes("n < 8", "n < 7"), `in __assert\w+, called by checked\(int\)`)
	a.matches(a.goesOn("n < 7", "n < 8"), `checked\(int\) runs again`)
	a.kept(before)

	a.crashes("\tcounter++;\n", null+"\tcounter++;\n")
	a.detach()
	crashed(t, cmd)
	if log := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(log, "ends now: it crashed") || strings.Contains(log, "goes on with the code it has") {
		t.Errorf("hotcraft said %s", log)
	}
}

func crashed(t *testing.T, cmd *exec.Cmd, or ...string) {
	t.Helper()
	if err := cmd.Wait(); err == nil || !slices.Contains(append(or, "segmentation fault"), strings.TrimSuffix(strings.TrimPrefix(err.Error(), "signal: "), " (core dumped)")) {
		t.Errorf("the program ended with %v", err)
	}
}

// The main thread of a program that was running has no second stack for a signal.
func TestAttachCrashFull(t *testing.T) {
	t.Parallel()
	attachedCrash(t, "depth(here - 1)", "depth(here + 1)", "the program ended")
}

func TestAttachCrashHopeless(t *testing.T) {
	t.Parallel()
	attachedCrash(t, "l(mutex);", "l(mutex); "+null, "the program crashed (segmentation fault) in ", "It can't go on: ", "the program ended")
}

func attachedCrash(t *testing.T, old, crash string, said ...string) {
	t.Helper()
	a, cmd := alone(t, "crash")
	a.attach(cmd)
	a.waitLog("watching")
	a.tryEdit("main.cpp", old, crash)
	a.ends(0)
	var or []string
	if runtime.GOOS == "darwin" {
		or = []string{"illegal instruction"} // that's how macOS ends one whose stack has no room for the signal
	}
	crashed(t, cmd, or...)
	log := strings.Join(a.snapshot(&a.log), "\n")
	for _, s := range said {
		if !strings.Contains(log, s) || strings.Contains(log, "It waits") {
			t.Errorf("want %q in %s", s, log)
		}
	}
}

// TestAttachRecorded attaches with the commands that an earlier -build showed.
func TestAttachRecorded(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.running("make")
	a.end()
	cmd := a.alone()
	a.cwd = "/"
	a.log, a.done = nil, make(chan error, 1)
	a.begin("", "attach", strconv.Itoa(cmd.Process.Pid))
	a.waitLog("watching")
	a.silent()
	a.patched(a.edit("lib/part.c", "* 1", "* 2"), "part_width")
	a.want(a.next(), "width", "6", "pid", strconv.Itoa(cmd.Process.Pid))
}

func TestAttachRefused(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app")
	a.save(filepath.Join(a.dir, "util.c"), "int nothing;\n")
	a.attach(cmd)
	a.turnedAway("util.c is newer than the running program")

	a.log, a.noted = nil, nil
	a.begin("", "attach", "-p", t.TempDir(), strconv.Itoa(cmd.Process.Pid))
	a.turnedAway("Give it the folder with compile_commands.json with -p")
	if said := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(said, "-build") {
		t.Errorf("hcc attach has no -build, but says %s", said)
	}

	a.log, a.noted = nil, nil
	a.begin("", "attach", "1073741824")
	a.turnedAway("there is no program with pid 1073741824")
	a.want(a.next(), "label", "v1")
}

// TestAttachForbidden attaches to a program of another user, and to one that
// the system protects.
func TestAttachForbidden(t *testing.T) {
	if os.Geteuid() != 0 {
		a := &app{t: t, done: make(chan error, 1)}
		a.begin("", "attach", "1")
		a.turnedAway("belongs to root: run hcc as that user or with sudo")
		if scope, _ := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope"); string(scope) == "1\n" {
			a, cmd := alone(t, "app")
			a.attach(cmd)
			a.turnedAway("use sudo hcc attach, or start the program with hcc run")
			a.want(a.next(), "label", "v1")
		}
		return
	}
	dir, err := os.MkdirTemp("", "hotcraft-forbidden-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	os.Chmod(dir, 0o755)
	b, _ := os.ReadFile(bin)
	copied := filepath.Join(dir, "hcc")
	if err := os.WriteFile(copied, b, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(copied, "attach", strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "belongs to root: run hcc as that user or with sudo") {
		t.Errorf("%v: %s", err, out)
	}
}

func TestReportAfterAttach(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app")
	a.attach(cmd)
	a.waitLog("watching")
	if out, code := a.in("report", "--", "./app"); code != 0 || !strings.Contains(a.text("hcc-report.txt"), "● watching") {
		t.Errorf("%d %s\n%s", code, out, a.text("hcc-report.txt"))
	}
}

func TestAttachEarly(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app")
	a.stalled()
	a.attach(cmd)
	a.waitLog("watching")
	first := a.next()
	a.patched(a.early("main.cpp", `return "v1"`, `return "v2"`), "label()")
	st := a.next()
	a.want(st, "label", "v2", "pid", first["pid"], "calls", st["tick"])
}

func TestStopAttachPatch(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.attach(a.alone())
	a.waitLogNote("compiled every file once")
	a.stopsPatch(syscall.SIGINT, 0)
}

func TestStopAttachDebugged(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a, cmd := alone(t, "app")
		a.attach(cmd)
		a.waitLog("watching")
		d := a.debug(name)
		if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "a debugger has stopped the program") {
			t.Fatalf("hotcraft said: %s", said)
		}
		at := time.Now()
		a.detach()
		if took := time.Since(at); took > 10*time.Second {
			t.Errorf("it took %v to end", took)
		}
		d.detach()
		was := a.next().num("tick")
		if st := a.next(); st.num("tick") <= was {
			t.Errorf("the program doesn't go on: %v", st)
		}
	})
}

func TestStopAttach(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	cmd := a.alone()
	a.hang("main.cpp")
	a.attach(cmd)
	a.waitLog("watching")
	a.stops(syscall.SIGINT, 0)
	a.waitLog("goes on with the code it has now")
	a.done = make(chan error, 1)
	was := a.next().num("tick")
	a.attach(cmd)
	a.waitLog("watching")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	st := a.next()
	a.want(st, "label", "v2")
	if st.num("tick") <= was {
		t.Errorf("state was lost: %v", st)
	}
	a.detach()
}

func TestAttachAsRoot(t *testing.T) {
	t.Parallel()
	a, cmd := alone(t, "app", "4")
	a.write("hotcraft.json", `{"compile_commands": "."}`)
	ran := a.marked()
	a.give(54321)
	a.cwd = a.dir
	pid := strconv.Itoa(cmd.Process.Pid)
	a.starts("attach", pid)
	a.turnedAway("hotcraft.json belongs to user 54321, so hcc doesn't use it. If you trust user 54321, name the folder of their compile_commands.json with -p",
		"compile_commands.json belongs to user 54321, so hcc doesn't run the commands in it. If you trust user 54321, name the folder with -p .", "run hcc as user 54321")
	a.env = []string{"SUDO_UID=54322"}
	a.starts("attach", pid)
	a.turnedAway("compile_commands.json belongs to user 54321")
	if ran() {
		t.Fatal("hcc ran another user's command as root")
	}
	a.env = []string{"SUDO_UID=54321"}
	a.starts("attach", pid)
	a.waitLog("watching")
	a.detach()
	a.env = nil
	a.starts("attach", "-v", "-p", ".", pid)
	a.waitLog("watching")
	a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()")
	if a.want(a.next(), "label", "v2"); !ran() {
		t.Error("this doesn't tell what ran")
	}
}
