package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildSlow has a compiler that hangs for commands with the text in the file
// "hang". The project's own build has another one.
func buildSlow(t *testing.T) *app {
	t.Helper()
	a := build(t, "app")
	a.slowDown()
	return a
}

func (a *app) slowDown() {
	a.t.Helper()
	compiler, db := filepath.Join(a.dir, "compiler"), filepath.Join(a.dir, "compile_commands.json")
	script := `#!/bin/sh
if [ -e '` + a.dir + `/hang' ]; then
	case "$*" in *"$(cat '` + a.dir + `/hang')"*)
		sleep 1000 &
		echo $$ $! >> '` + a.dir + `/hung'
		wait
	esac
fi
exec "$@"
`
	b, err := os.ReadFile(db)
	if err != nil {
		a.t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		a.t.Fatal(err)
	}
	for _, e := range entries {
		e["arguments"] = append([]any{compiler}, e["arguments"].([]any)...)
	}
	b, _ = json.Marshal(entries)
	if err := os.WriteFile(db, b, 0o600); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(compiler, []byte(script), 0o700); err != nil {
		a.t.Fatal(err)
	}
}

// ready starts a program and waits until its files are compiled.
func (a *app) ready(mode string, flags []string, args ...string) {
	a.t.Helper()
	a.start(mode, flags, args...)
	a.waitLogNote("compiled every file once")
}

func (a *app) hang(text string) { a.put("hang", text) }

func (a *app) put(name, text string) {
	a.t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), []byte(text), 0o600); err != nil {
		a.t.Fatal(err)
	}
}

// hung waits for a command that hangs, and lets later ones pass.
func (a *app) hung() (pids []string) {
	a.t.Helper()
	path := filepath.Join(a.dir, "hung")
	a.poll("a command that hangs", func() bool {
		b, _ := os.ReadFile(path)
		pids = strings.Fields(string(b))
		return strings.HasSuffix(string(b), "\n")
	})
	os.Remove(filepath.Join(a.dir, "hang"))
	return pids
}

func (a *app) gone(pids []string) {
	a.t.Helper()
	a.poll("the end of the commands", func() bool { return !goesOn(pids) })
	os.Remove(filepath.Join(a.dir, "hung"))
}

func goesOn(pids []string) bool {
	out, _ := exec.Command("ps", "-o", "stat=", "-p", strings.Join(pids, ",")).Output()
	for l := range strings.Lines(string(out)) {
		if !strings.HasPrefix(l, "Z") {
			return true
		}
	}
	return false
}

// stops sends hotcraft a signal while a command hangs, and wants an end
// without leftovers.
func (a *app) stops(sig syscall.Signal, code int) {
	a.t.Helper()
	pids, to := a.hung(), a.cmd.Process.Pid
	if a.group {
		to = -to
	}
	at := time.Now()
	syscall.Kill(to, sig)
	a.ends(code)
	took := time.Since(at)
	a.t.Logf("it ended after %v", took.Round(time.Millisecond))
	if took > 3*time.Second {
		a.t.Errorf("it took %v to end", took)
	}
	if goesOn(pids) {
		a.t.Errorf("a command goes on: %v", pids)
	}
	a.leavesNothing()
}

func (a *app) leavesNothing() {
	a.t.Helper()
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), fmt.Sprintf("hotcraft-%d-*", a.cmd.Process.Pid))); len(left) > 0 {
		a.t.Errorf("left behind: %v", left)
	}
}

func TestStop(t *testing.T) {
	t.Parallel()
	for n, s := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		i := 0
		during := func(name string, test func(t *testing.T, a *app)) {
			if i++; i%3 != n {
				return // one signal each, to save time
			}
			t.Run(name+"/"+s.sig.String(), func(t *testing.T) {
				t.Parallel()
				a := buildSlow(t)
				a.group = s.sig == syscall.SIGINT
				test(t, a)
			})
		}
		mode, build := os.Getenv("HOTCRAFT_FAST"), func(a *app) []string {
			return []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}
		}
		during("the first compile", func(t *testing.T, a *app) {
			a.hang("main.cpp")
			a.launch(mode, []string{"-p", a.dir}, a.dir+"/app")
			a.stops(s.sig, s.code)
		})
		during("the first save", func(t *testing.T, a *app) {
			a.hang("main.cpp")
			a.start("off", nil)
			replace(t, a.dir+"/other.cpp", "counter = 500", "counter = 600")
			a.waitLogNote("compiling every file once first")
			a.stops(s.sig, s.code)
		})
		during("the first build", func(t *testing.T, a *app) {
			a.put("build.sh", "cd '"+a.dir+"'; sleep 1000 & echo $$ $! > hung; wait")
			a.launch(mode, build(a), a.dir+"/app")
			a.stops(s.sig, s.code)
		})
		during("a precompiled header", func(t *testing.T, a *app) {
			a.hang("c++-header")
			a.start("all", nil)
			a.stops(s.sig, s.code)
		})
		during("a save", func(t *testing.T, a *app) {
			a.ready("off", nil)
			a.hang("main.cpp")
			replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
			a.stops(s.sig, s.code)
		})
		during("a build", func(t *testing.T, a *app) {
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.ready(mode, build(a)[2:])
			a.put("build.sh", "cd '"+a.dir+"'; sleep 1000 & echo $$ $! > hung; wait")
			replace(t, a.dir+"/app.h", "int a, b;", "int a, b, c;")
			a.stops(s.sig, s.code)
		})
		during("the compile after a build", func(t *testing.T, a *app) {
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.ready("off", build(a)[2:])
			a.crashed()
			a.hang("main.cpp")
			replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
			a.poll("the end of the build", func() bool { return a.has("built") })
			a.stops(s.sig, s.code)
		})
		during("a restart without a build", func(t *testing.T, a *app) {
			a.ready("off", build(a)[2:])
			a.crashed()
			a.hang("main.cpp")
			replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
			a.stops(s.sig, s.code)
			if a.has("built") {
				t.Error("this was to test a restart without a build")
			}
		})
		during("the generate command", func(t *testing.T, a *app) {
			a.put("in.txt", "one")
			a.put("gen.sh", "sleep 1000 & echo $$ $! > hung; wait")
			a.configured(settings{"generate": "sh gen.sh", "generate_from": []string{"in.txt"}})
			a.put("in.txt", "the second one")
			a.stops(s.sig, s.code)
		})
	}
}

// crashed has the next save lead to a build. It leaves a file when that ends.
func (a *app) crashed() {
	a.t.Helper()
	script, _ := os.ReadFile(a.dir + "/build.sh")
	a.put("build.sh", string(script)+"echo >> built\n")
	syscall.Kill(a.next().num("pid"), syscall.SIGSEGV)
	a.waitLog("the program crashed")
}

func (a *app) has(name string) bool {
	_, err := os.Stat(filepath.Join(a.dir, name))
	return err == nil
}

// The program ignores the signal, and is killed after a while. It must not
// start again because of the save.
func TestStopIgnored(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.env = []string{"STUBBORN=1"}
	a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.hang("main.cpp")
	replace(t, a.dir+"/app.h", "int a, b;", "int a, b, c;")
	pids := a.hung()
	a.cmd.Process.Signal(syscall.SIGTERM)
	a.ends(137)
	if goesOn(pids) {
		t.Errorf("a command goes on: %v", pids)
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restarted") || strings.Count(log, "building") > 1 {
		t.Error(log)
	}
}

// The program goes on for a while after the signal. Nothing may start it again
// then.
func TestStopOrders(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.env = []string{"STUBBORN=1"}
	a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.cmd.Process.Signal(syscall.SIGTERM)
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	for _, order := range []string{"patch", "restart"} {
		if out, err := a.hcc(order); err == nil {
			t.Errorf("hcc %s: %s", order, out)
		}
	}
	a.ends(137)
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restarted") || strings.Contains(log, "patched label") || strings.Count(log, "building") > 1 {
		t.Error(log)
	}
}

// hcc has asked the old program to end, and waits for that.
func TestStopRestart(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]string{"without a build": "HOTCRAFT_RESTART=", "with a build": "HOTCRAFT_RESTART=build"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.env = []string{"ASKS=" + a.dir + "/asks", env}
			a.put("asks", "")
			a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
			go a.hcc("restart")
			a.poll("the restart", func() bool { return !a.has("asks") })
			a.cmd.Process.Signal(syscall.SIGTERM)
			a.ends(137)
			if a.logged("restarted") > 0 {
				t.Error("the program started again")
			}
		})
	}
}

// The old program waits for hcc when it loads a library on its way out.
func TestStopLoading(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.env = []string{"LAST=1"}
	a.ready("off", nil, a.dir)
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2") // from now on hotcraft hears of the library
	a.restart()
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "killed") {
		t.Errorf("it waited:\n%s", log)
	}
}

// A restart doesn't wait for what hangs.
func TestRestartStops(t *testing.T) {
	t.Parallel()
	press := func(a *app) { a.cmd.Process.Signal(syscall.SIGQUIT) }
	ask := func(a *app) { go a.hcc("restart") }
	for how, restart := range map[string]func(*app){"asked": ask, "pressed": press} {
		during := func(what, label string, hang func(t *testing.T, a *app)) {
			t.Run(what+"/"+how, func(t *testing.T) {
				t.Parallel()
				a := buildSlow(t)
				a.group = true
				hang(t, a)
				pids := a.hung()
				restart(a)
				a.gone(pids)
				a.waitLog("● restarted")
				a.want(a.next(), "label", label)
			})
		}
		edit := func(t *testing.T, a *app) {
			a.hang("main.cpp")
			replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
		}
		build := func(a *app) []string { return []string{"-build", "sh '" + a.dir + "/build.sh'"} }
		during("the first compile", "v1", func(t *testing.T, a *app) {
			a.hang("main.cpp")
			a.start("off", nil)
		})
		during("the first compile before a build", "v1", func(t *testing.T, a *app) {
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.hang("main.cpp")
			a.start("off", build(a))
		})
		during("a save", "v2", func(t *testing.T, a *app) {
			a.ready("off", nil)
			edit(t, a)
		})
		during("a save after the end", "v2", func(t *testing.T, a *app) {
			a.ready("off", nil)
			a.edit("other.cpp", "return scale(7);", "extern int nowhere(); return nowhere();")
			syscall.Kill(-a.cmd.Process.Pid, syscall.SIGQUIT)
			a.waitLog("the next save tries again")
			replace(t, a.dir+"/other.cpp", "extern int nowhere(); return nowhere();", "return scale(9);")
			edit(t, a)
		})
		during("the generate command", "v2", func(t *testing.T, a *app) {
			a.put("in.txt", "one")
			a.put("gen.sh", "[ -e done ] || { touch done; sleep 1000 & echo $$ $! > hung; wait; }; sed -i.old s/v1/v2/ main.cpp")
			a.configured(settings{"generate": "sh gen.sh", "generate_from": []string{"in.txt"}})
			a.put("in.txt", "the second one")
		})
	}
}

func TestStopPatch(t *testing.T) {
	t.Parallel()
	for sig, code := range map[syscall.Signal]int{syscall.SIGINT: 130, syscall.SIGTERM: 143} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			a := buildSlow(t)
			a.group = sig == syscall.SIGINT
			a.ready("off", nil)
			a.stopsPatch(sig, code)
		})
	}
}

// stopsPatch sends a signal while hcc patch waits for a compile.
func (a *app) stopsPatch(sig syscall.Signal, code int) {
	a.t.Helper()
	a.says("pause", "paused")
	a.hang("main.cpp")
	replace(a.t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	asked := make(chan string, 1)
	go func() {
		out, _ := a.hcc("patch")
		asked <- out
	}()
	a.stops(sig, code)
	select {
	case <-asked:
	case <-time.After(wait()):
		a.t.Error("hcc patch still waits")
	}
}

func TestCompileLimit(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.env = []string{"HOTCRAFT_FAST=off"}
	limit := int(max(10*time.Second, wait()/2).Seconds()) // the other compiles have to manage it
	a.configured(settings{"compile_limit": limit})
	a.waitLogNote("compiled every file once")
	pid := a.next()["pid"]
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	pids := a.hung()
	a.waitLog("✗ main.cpp: the compiler wasn't done after")
	a.gone(pids)
	a.want(a.next(), "label", "v1", "pid", pid)
	replace(t, a.dir+"/main.cpp", `"v2"`, `"v3"`)
	a.waitLog("✓ patched label()")
	a.want(a.next(), "label", "v3", "pid", pid)
}

func TestNewerSave(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.ready("off", nil)
	pid := a.next()["pid"]
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	pids := a.hung()
	time.Sleep(3 * time.Second)
	at := time.Now()
	replace(t, a.dir+"/main.cpp", `"v2"`, `"v3"`)
	line := a.waitLog("patched label()")
	took := time.Since(at)
	a.gone(pids)
	a.want(a.next(), "label", "v3", "pid", pid)
	var ms int
	if _, err := fmt.Sscanf(line[strings.LastIndex(line, "·"):], "· %dms", &ms); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	if said := time.Duration(ms) * time.Millisecond; said > took+100*time.Millisecond {
		t.Errorf("it says %v, but the last save was %v ago", said, took)
	}
	for _, l := range a.snapshot(&a.log) {
		var waited string
		if n, _ := fmt.Sscanf(l, "hcc · waited %s for the save,", &waited); n == 1 {
			if d, err := time.ParseDuration(waited); err != nil || d > took+100*time.Millisecond {
				t.Errorf("%q, but the last save was %v ago", l, took)
			}
		}
	}

	// Another file, and then both together.
	from := len(a.snapshot(&a.log))
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", `"v3"`, `"v4"`)
	pids = a.hung()
	replace(t, a.dir+"/util.c", `"c1"`, `"c2"`)
	said := a.waitLogFrom(from, "patched")
	a.gone(pids)
	for _, f := range []string{"label()", "c_name"} {
		if !strings.Contains(said, f) {
			t.Errorf("%q lacks %s", said, f)
		}
	}
	a.want(a.next(), "label", "v4", "pid", pid)
	if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "✓ patched"); n != 2 {
		t.Errorf("patched %d times, want 2", n)
	}
}

// The first save waits until hotcraft has compiled every file once.
func TestNewerSaveAtStart(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.hang("other.cpp")
	a.start("off", nil)
	pid, pids := a.next()["pid"], a.hung()
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`, "int twice(int x)", "int more() { return 0; }\nint twice(int x)") // which needs all files
	a.waitLogNote("compiling every file once first")
	replace(t, a.dir+"/main.cpp", `"v2"`, `"v3"`)
	time.Sleep(200 * time.Millisecond)
	hung, _ := strconv.Atoi(pids[1])
	syscall.Kill(hung, syscall.SIGKILL)
	a.waitLog("✓ patched label()")
	a.want(a.next(), "label", "v3", "pid", pid)
	if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "✓ patched"); n != 1 {
		t.Errorf("patched %d times, want 1", n)
	}
}

func TestNewerSaveBeforeRestart(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.crashed()
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	pids := a.hung()
	replace(t, a.dir+"/main.cpp", `"v2"`, `"v3"`)
	a.waitLog("restarted")
	a.gone(pids)
	a.want(a.next(), "label", "v3")
	if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "restarted"); n != 1 || a.has("built") {
		t.Errorf("restarted %d times, with a build: %v", n, a.has("built"))
	}
}

func TestStopLibrary(t *testing.T) {
	t.Parallel()
	// The library comes later than the program, so its source isn't compiled yet.
	load := func(t *testing.T) *app {
		t.Parallel()
		a := buildLibs(t)
		a.sh("mv", library("plugin"), "later")
		a.slowDown()
		a.ready("off", nil, a.dir)
		a.edit("engine.cpp", "side * side", "side * side + 1") // from now on hotcraft hears of the library
		a.hang("plugin.cpp")
		a.rewrite("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
		a.sh("mv", "later", library("plugin"))
		a.touch("load")
		return a
	}
	t.Run("another save", func(t *testing.T) {
		a := load(t)
		pids, from := a.hung(), len(a.snapshot(&a.log))
		a.rewrite("engine.cpp", "side * side + 1", "side * side + 2")
		a.waitLogFrom(from, "plugin.cpp was changed after "+library("plugin")+" was built")
		a.gone(pids)
		a.patched(a.waitLogFrom(from, "patched "), "Square::area() const")
		a.want(a.next(), "area", "11")
	})
	t.Run("a save of its source", func(t *testing.T) {
		t.Parallel()
		a := buildLibs(t)
		a.slowDown()
		a.ready("off", nil, a.dir)
		a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
		if said := a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + x"); !strings.Contains(said, "compile error") {
			t.Fatalf("a mistake: %s", said)
		}
		a.hang("plugin.cpp")
		a.rewrite("plugin.cpp", "counter * 10 + x", "counter * 10 + y")
		pids := a.hung()
		a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
		from := len(a.snapshot(&a.log))
		a.rewrite("plugin.cpp", "counter * 10 + y", "counter * 10 + 3")
		a.patched(a.waitLogFrom(from, "patched "), "plugin_tick")
		a.gone(pids)
		st := a.next()
		a.want(st, "plugin", itoa(st.num("plugin")/10)+"3")
	})
	t.Run("terminated", func(t *testing.T) {
		a := load(t)
		a.stops(syscall.SIGTERM, 143)
		for _, l := range a.snapshot(&a.out) {
			if strings.Contains(l, " plugin=") {
				t.Errorf("the library ran as it was built: %s", l)
			}
		}
	})
}

// A debugger that has the program stopped keeps it from ending, and from
// letting hotcraft go.
func TestStopDebugged(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := build(t, "app")
		a.start("off", nil)
		d := a.debug(name)
		a.cmd.Process.Signal(syscall.SIGTERM)
		a.waitLog("a debugger holds the program")
		a.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-a.over:
		case <-time.After(5 * time.Second):
			t.Error("hotcraft goes on")
		}
		if runtime.GOOS == "darwin" { // the program only dies now, and it has hotcraft's output
			d.cmd.Process.Kill()
		}
		a.ends(137)
	})
}

// The program crashes while a save is compiled. That can't wait for the
// compile, and the save goes into the restart.
func TestCrashStopsCompile(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	pid := a.next().num("pid")
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	pids := a.hung()
	syscall.Kill(pid, syscall.SIGSEGV)
	a.waitLog("the program crashed")
	a.waitLog("restarted")
	a.gone(pids)
	a.want(a.next(), "label", "v2")
}

func TestStopTest(t *testing.T) {
	t.Parallel()
	a := tests(t, "ninja")
	a.touch("hold")
	a.compiled()
	build := exec.Command("ninja", "-C", a.dir+"/build", "-j50")
	if err := build.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		build.Process.Signal(sigterm)
		build.Wait()
	}()
	a.halfway()
	a.put("hung", "0\n")
	a.begin(os.Getenv("HOTCRAFT_FAST"), "test", a.dir+"/tests/shapes_test.cpp", "--", "shapes")
	a.waitLog("a build is running in " + a.dir + "/build")
	a.stops(syscall.SIGTERM, 143)
}

// piped gives what hcc says to a pipe, and returns that once hcc watches the program.
func (a *app) piped(start func()) *os.File {
	a.t.Helper()
	pipe := filepath.Join(a.dir, "said")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		a.t.Fatal(err)
	}
	a.bin = filepath.Join(a.dir, "hcc")
	if err := os.WriteFile(a.bin, []byte("#!/bin/sh\nexec '"+bin+"' \"$@\" 2> '"+pipe+"'\n"), 0o755); err != nil {
		a.t.Fatal(err)
	}
	start()
	said, err := os.Open(pipe)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { said.Close() })
	for lines := bufio.NewScanner(said); !strings.Contains(lines.Text(), "watching"); {
		if !lines.Scan() {
			a.t.Fatal("hcc ended before it watched the program")
		}
	}
	return said
}

// unread gives what hcc says to a pipe that is full once hcc watches the program, and that nobody reads any more.
func (a *app) unread(start func()) {
	a.t.Helper()
	full, err := os.OpenFile(a.piped(start).Name(), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		a.t.Fatal(err)
	}
	defer full.Close()
	full.SetWriteDeadline(time.Now().Add(time.Second))
	full.Write(make([]byte, 1<<20))
}

func TestStopUnread(t *testing.T) {
	t.Parallel()
	for name, stuck := range map[string]bool{"at the end": false, "before": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.unread(func() { a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, a.dir+"/app") })
			pid := a.next().num("pid")
			if stuck {
				replaceAll(t, a.dir+"/main.cpp", `label() { return "`, `label() { return "v2"; "`)
				time.Sleep(2 * time.Second) // hcc can't even say that it compiles
			}
			at := time.Now()
			a.cmd.Process.Signal(syscall.SIGTERM)
			a.ends(143)
			if took := time.Since(at); took > wait()/3 {
				t.Errorf("it took %v to end", took)
			}
			if alive(pid) {
				t.Error("the program still runs")
			}
			a.leavesNothing()
		})
	}
}

// Another program read what hcc says, and has ended.
func TestStopReader(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.piped(func() { a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, a.dir+"/app") }).Close()
	for _, label := range []string{"v2", "v3"} {
		replaceAll(t, a.dir+"/main.cpp", `label() { return "`, `label() { return "`+label+`"; "`)
		a.poll("the save", func() bool { return a.next()["label"] == label })
	}
	a.cmd.Process.Signal(syscall.SIGTERM)
	a.ends(143)
	a.leavesNothing()
}

// hcc is killed, and its build goes on and leaves a server behind. The next hcc waits only for the build.
func TestStopKilledBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	script, _ := os.ReadFile(a.dir + "/build.sh")
	a.put("build.sh", "cd '"+a.dir+"'\necho begins >> builds\nsleep 1000 > /dev/null 2>&1 &\necho $! >> servers\n: > ready\nwhile [ -e hold ]; do sleep 0.02; done\n"+string(script)+"echo ends >> builds\n")
	t.Cleanup(func() {
		b, _ := os.ReadFile(a.dir + "/servers")
		for _, pid := range strings.Fields(string(b)) {
			exec.Command("kill", pid).Run()
		}
	})
	a.put("hold", "")
	flags := []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}
	a.launch("off", flags, a.dir+"/app")
	a.poll("the build", func() bool { return a.has("ready") })
	a.cmd.Process.Kill()
	b := &app{t: t, dir: a.dir, done: make(chan error, 1)}
	b.launch("off", flags, a.dir+"/app")
	b.waitLog("another build uses " + a.dir)
	os.Remove(a.dir + "/hold")
	b.waitLog("watching")
	b.next()
	if builds, _ := os.ReadFile(a.dir + "/builds"); string(builds) != "begins\nends\nbegins\nends\n" {
		t.Errorf("the builds:\n%s", builds)
	}
}
