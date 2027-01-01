package e2e

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type debugger struct {
	t    *testing.T
	name string
	pid  int // of the program
	cmd  *exec.Cmd
	in   io.Writer
	mu   sync.Mutex
	out  []string
	n    int

	ignored bool // the program shouldn't stop at the last breakpoint
}

func eachDebugger(t *testing.T, f func(t *testing.T, name string)) {
	t.Parallel()
	for _, name := range []string{"gdb", "lldb"} {
		t.Run(name, func(t *testing.T) {
			if name == "gdb" && runtime.GOOS == "darwin" {
				t.Skip("gdb can't debug programs on a Mac with Apple silicon")
			}
			need(t, name)
			t.Parallel()
			f(t, name)
		})
	}
}

func (a *app) debug(name string) *debugger {
	a.t.Helper()
	args := []string{"-nx", "-q"}
	if name == "lldb" {
		args = []string{"--no-lldbinit"}
	}
	d := &debugger{t: a.t, name: name, cmd: exec.Command(name, args...)}
	if _, err := fmt.Sscan(a.pid(), &d.pid); err != nil {
		a.t.Fatal(err)
	}
	d.in, _ = d.cmd.StdinPipe()
	r, _ := d.cmd.StdoutPipe()
	d.cmd.Stderr = d.cmd.Stdout
	if err := d.cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	go func() {
		for sc := bufio.NewScanner(r); sc.Scan(); {
			d.mu.Lock()
			d.out = append(d.out, sc.Text())
			d.mu.Unlock()
		}
	}()
	a.t.Cleanup(func() {
		d.cmd.Process.Kill()
		d.cmd.Wait()
		if a.t.Failed() {
			d.mu.Lock()
			a.t.Logf("%s said:\n%s", name, strings.Join(d.out, "\n"))
			d.mu.Unlock()
		}
	})
	if name == "gdb" {
		d.do("set prompt")
		d.do("set pagination off")
		d.do("set debuginfod enabled off")
	} else {
		d.do("script lldb.debugger.SetAsync(False)")
		if runtime.GOOS == "darwin" {
			d.do("settings set plugin.jit-loader.gdb.enable on")
			d.do("settings set platform.plugin.darwin.ignored-exceptions EXC_BAD_ACCESS")
		}
	}
	said := ""
	for range 10 { // hotcraft may just be pausing the program with ptrace
		said = d.do("attach " + map[string]string{"gdb": "", "lldb": "-p "}[name] + itoa(d.pid))
		if !strings.Contains(said, "attach failed") && !strings.Contains(said, "Could not attach") {
			return d
		}
		time.Sleep(100 * time.Millisecond)
	}
	if strings.Contains(said, "not permitted") && os.Getenv("HOTCRAFT_WANT") != "ptrace" {
		a.t.Skip(said)
	}
	a.t.Fatal(said)
	return nil
}

func (a *app) pid() string {
	a.t.Helper()
	out := a.snapshot(&a.out)
	return parse(out[len(out)-1])["pid"]
}

func (d *debugger) send(command string) (from int, mark string) {
	d.t.Helper()
	d.mu.Lock()
	from = len(d.out)
	d.mu.Unlock()
	d.n++
	mark = fmt.Sprintf("<%d>", d.n)
	echo := `echo \n` + mark + `\n`
	if d.name == "lldb" {
		echo = `script print("` + mark + `")`
	}
	if _, err := io.WriteString(d.in, command+"\n"+echo+"\n"); err != nil {
		d.t.Fatal(err)
	}
	return from, mark
}

func (d *debugger) answer(from int, mark string) string {
	d.t.Helper()
	for end := time.Now().Add(4 * wait()); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		out := d.out[from:]
		for i, l := range out {
			if l == mark {
				said := strings.Join(out[:i], "\n")
				d.mu.Unlock()
				return said
			}
		}
		d.mu.Unlock()
	}
	d.t.Fatalf("no answer from %s", d.name)
	return ""
}

func (d *debugger) do(command string) string {
	d.t.Helper()
	return d.answer(d.send(command))
}

// run lets the program go on while f runs.
func (d *debugger) run(f func()) string {
	d.t.Helper()
	from, mark := d.send("continue")
	over, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-over:
				return
			case <-time.After(20 * time.Millisecond):
			}
			d.mu.Lock()
			said := strings.Join(d.out[from:], "\n")
			d.mu.Unlock()
			// lldb stops there anyway if another thread is at its own breakpoint for new code.
			if d.name == "lldb" && d.ignored && strings.Contains(said, mark) && strings.Contains(said, "stop reason = breakpoint") {
				d.t.Log("lldb stopped at a breakpoint that it should ignore")
				from, mark = d.send("continue")
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	f()
	close(over)
	<-stopped
	syscall.Kill(d.pid, syscall.SIGINT)
	return d.answer(from, mark)
}

// editBeside is for a debugger that may hold the program for a while to read new code.
func (a *app) editBeside(file string, pairs ...string) string {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	said := a.edit(file, pairs...)
	if strings.Contains(said, "a debugger has stopped the program") {
		said = a.waitLogFrom(from+1, "hcc ")
	}
	return said
}

func (d *debugger) detach() {
	d.t.Helper()
	d.do("detach")
	if d.name == "lldb" { // it can leave a SIGSTOP behind, in any program
		syscall.Kill(d.pid, syscall.SIGCONT)
	}
}

func (d *debugger) want(said string, texts ...string) {
	d.t.Helper()
	for _, text := range texts {
		if !strings.Contains(said, text) {
			d.t.Fatalf("%s didn't say %q:\n%s", d.name, text, said)
		}
	}
}

func (d *debugger) print(what string) int {
	d.t.Helper()
	said := d.do("print " + what)
	m := regexp.MustCompile(`(?m)(?:^\$\d+ = |^\((?:const )?int\) (?:\$\d+ = )?)(-?\d+)$`).FindStringSubmatch(said)
	if m == nil {
		d.t.Fatalf("%s: %s", what, said)
	}
	n := 0
	fmt.Sscan(m[1], &n)
	return n
}

func (d *debugger) breakAt(file string, line int) string {
	d.t.Helper()
	d.ignored = false
	return d.do(map[string]string{"gdb": "break ", "lldb": "breakpoint set -y "}[d.name] + fmt.Sprintf("%s:%d", file, line))
}

func (d *debugger) breakIn(function string) string {
	d.t.Helper()
	d.ignored = false
	return d.do(map[string]string{"gdb": "break ", "lldb": "breakpoint set -n "}[d.name] + function)
}

func (d *debugger) deleteAll() {
	d.t.Helper()
	d.do(map[string]string{"gdb": "delete", "lldb": "breakpoint delete -f"}[d.name])
}

func (a *app) line(file, text string) int {
	a.t.Helper()
	b, err := os.ReadFile(filepath.Join(a.dir, file))
	if err != nil {
		a.t.Fatal(err)
	}
	before, _, ok := strings.Cut(string(b), text)
	if !ok {
		a.t.Fatalf("%q isn't in %s", text, file)
	}
	return strings.Count(before, "\n") + 1
}

const stepBody, stepEdit = "\tcalls++;\n\ttls_calls++;\n", "\tint doubled = x * 2;\n\tcalls++;\n\tPair both = {doubled, calls};\n\ttls_calls += both.a - doubled + 1;\n"

func TestDebugger(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := start(t)
		call := a.line("main.cpp", "int calls = step(1);") // main keeps the lines of the build
		a.patched(a.edit("main.cpp", stepBody, stepEdit), "step(int)")
		d := a.debug(name)
		at := a.line("main.cpp", "Pair both")
		d.breakAt("main.cpp", at)
		d.want(d.do("continue"), "step", fmt.Sprintf("main.cpp:%d", at), "Pair both = {doubled, calls};")
		d.want(d.do("bt"), "step", "x=1", fmt.Sprintf("main.cpp:%d", call))
		calls := d.print("calls")
		if got, want := []int{d.print("x"), d.print("doubled"), d.print("counter"), d.print("total")}, []int{1, 2, calls - 1, 1000 + calls - 1}; fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("x, doubled, counter, total are %v, want %v", got, want)
		}
		d.want(d.do("next"), "tls_calls += both.a")
		d.want(d.do("print both"), "2", itoa(calls))
		d.want(d.do("step"), "counter += 1;")
		d.want(d.do("finish"), "main")
		d.deleteAll()
		if name == "gdb" && !strings.Contains(os.Getenv("CC"), "clang") {
			d.breakAt("main.cpp", call)
			d.want(d.do("continue"), fmt.Sprintf("main.cpp:%d", call))
			d.deleteAll()
			if runtime.GOARCH == "arm64" { // there gdb goes past it without a breakpoint
				d.breakAt("main.cpp", a.line("main.cpp", "int doubled = x * 2;"))
				d.want(d.do("step"), "step (x=", "int doubled = x * 2;")
				d.deleteAll()
			} else {
				said := d.do("step") + d.do("step") + d.do("step")
				d.want(said, "step (x=", "int doubled = x * 2;")
			}
		}

		d.run(func() { a.patched(a.editBeside("other.cpp", "counter += 1;", "counter += 20;"), "other_bump()") })
		said := d.breakIn("other_bump")
		if n := strings.Count(said, "other"); n == 0 {
			t.Errorf("no breakpoint: %s", said)
		}
		at = a.line("other.cpp", "counter += 20;")
		for range 2 { // gdb may also stop in the old one, at the jump
			if said = d.do("continue"); strings.Contains(said, "counter += 20") {
				break
			}
		}
		d.want(said, fmt.Sprintf("other.cpp:%d", at))
		d.deleteAll()
		d.detach()
		was := a.next()
		a.patched(a.edit("main.cpp", "both.a - doubled + 1", "both.a - doubled + 2"), "step(int)")
		if now := a.next(); now.num("calls") != now.num("tick") || now.num("tls")-was.num("tls") <= now.num("tick")-was.num("tick") {
			t.Errorf("%v, then %v", was, now)
		}
	})
}

func TestDebuggerLambda(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startProgram(t, "files")
		a.patched(a.edit("main.cpp", "\treturn calls;", "\tauto far = [](int more) {\n\t\treturn more * 1000;\n\t};\n\treturn calls + far(x);"), "step(int)", "*")
		d := a.debug(name)
		at := a.line("main.cpp", "return more")
		stops := func() {
			t.Helper()
			d.breakAt("main.cpp", at)
			d.want(d.do("continue"), fmt.Sprintf("main.cpp:%d", at), "return more * ")
			if more := d.print("more"); more != 1 {
				t.Errorf("more is %d", more)
			}
			d.want(d.do("bt"), "step", "main.cpp:"+itoa(at+2))
			d.deleteAll()
			d.want(d.do("finish"), "step")
		}
		stops()
		d.run(func() {
			a.patched(a.editBeside("main.cpp", "more * 1000", "more * 2000"), "*")
			a.next()
		})
		stops()
		d.detach()
		a.next()
	})
}

// A file that was in the project already, but not in the program. Then it gets
// a global that has to be set up.
func TestDebuggerNewFile(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := build(t, "files")
		a.write("spare.cpp", "#include \"app.h\"\nint from_new_file(int x) {\n\tint twice = x * 2;\n\treturn twice;\n}\n")
		a.list("spare.cpp")
		a.sh("touch", "app")
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
		stops := func() *debugger {
			d := a.debug(name)
			at := a.line("spare.cpp", "return twice;")
			d.breakAt("spare.cpp", at)
			d.want(d.do("continue"), "from_new_file", fmt.Sprintf("spare.cpp:%d", at), "return twice;")
			d.want(d.do("bt"), "from_new_file", "extra", "main.cpp")
			d.deleteAll()
			return d
		}
		d := stops()
		if x, twice := d.print("x"), d.print("twice"); x != 1 || twice != 2 {
			t.Errorf("x and twice are %d and %d", x, twice)
		}
		d.detach()
		a.next()

		a.patched(a.edit("spare.cpp", "int from_new_file(int x) {\n", "#include <stdlib.h>\nstatic int later = atoi(\"40\");\nint from_new_file(int x) {\n\tx += later;\n"), "from_new_file(int)", "*")
		a.want(a.next(), "extra", "82")
		d = stops()
		if x, twice, later := d.print("x"), d.print("twice"), d.print("later"); x != 41 || twice != 82 || later != 40 {
			t.Errorf("x, twice and later are %d, %d and %d", x, twice, later)
		}
		d.detach()
		a.next()
	})
}

// ignore makes the last breakpoint count its hits without stopping.
func (d *debugger) ignore() {
	d.t.Helper()
	d.ignored = true
	if d.name == "gdb" {
		d.do("ignore $bpnum 1000000")
	} else {
		d.do("breakpoint modify -i 1000000")
	}
}

func (a *app) shows(key, value string) {
	a.t.Helper()
	a.poll(key+"="+value, func() bool {
		out := a.snapshot(&a.out)
		return parse(out[len(out)-1])[key] == value
	})
}

const ordersProgram = `#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

extern int (*const hots[64])(int);
static int counter = 0;
int total = 1000, bad = 0;

int step(int x) {
	static int calls = 0;
	calls++;
	counter += 1;
	total += x;
	return calls;
}

const char *label() { return "v1"; }

int twice(int x) { return x * 2; }

static void *worker(void *) {
	for (long n = 0;; n++) {
		int r = hots[n & 63](1000);
		if (r <= 1000 || r > 2000) __atomic_fetch_add(&bad, 1, __ATOMIC_RELAXED);
	}
}

int main() {
	pthread_t threads[2];
	for (pthread_t &t : threads) pthread_create(&t, NULL, worker, NULL);
	int (*fp)(int) = &twice;
	for (int tick = 1;; tick++) {
		int calls = step(1);
		printf("tick=%d pid=%d calls=%d counter=%d total=%d label=%s twice=%d bad=%d\n",
		       tick, (int)getpid(), calls, counter, total, label(), fp(5), bad);
		fflush(stdout);
		usleep(5000);
	}
}
`

// leafFrames gives small functions a prologue, and a line of its own for what comes
// after it. Without them, a debugger's breakpoint is at the start of the function, where
// the jump goes.
func leafFrames(program string) (string, []string) {
	if runtime.GOARCH == "arm64" {
		return regexp.MustCompile(`(?m)^(.*\)) \{ (return .*;) \}$`).ReplaceAllString(program, "$1 {\n\t$2\n}"), []string{"-mno-omit-leaf-frame-pointer"}
	}
	return program, nil
}

func TestDebuggerOrders(t *testing.T) {
	hot, err := os.ReadFile("testdata/app/hot.cpp")
	if err != nil {
		t.Fatal(err)
	}
	eachDebugger(t, func(t *testing.T, name string) {
		for _, flag := range []string{"-g", "-fcf-protection=none"} {
			if flag != "-g" && runtime.GOARCH != "amd64" {
				continue
			}
			program, options := leafFrames(ordersProgram)
			a := buildFiles(t, map[string]string{"main.cpp": program, "hot.cpp": string(hot)}, func(string) []string { return append([]string{"-g", "-O0", flag, "-pthread"}, options...) })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.prepared("main.cpp") // at a low priority, which the breakpoints below leave no time for
			d := a.debug(name)
			for i, version := range []string{"v2", "v3", "v4"} {
				before := []string{"label", "twice", "main.cpp:" + itoa(a.line("main.cpp", "return calls"))}[i]
				if file, line, ok := strings.Cut(before, ":"); ok {
					n := 0
					fmt.Sscan(line, &n)
					d.breakAt(file, n)
				} else {
					d.breakIn(before)
				}
				d.want(d.do("continue"), "main.cpp:")
				d.ignore()
				was := "v" + itoa(i+1)
				said := d.run(func() {
					a.patched(a.editBeside("main.cpp", `"`+was+`"`, `"`+version+`"`, "return x * "+itoa(i+2), "return x * "+itoa(i+3), []string{"counter += 1;", "x > 1000", "x > 2000"}[i], []string{"counter += 1; if (x > 1000) calls = 0;", "x > 2000", "x > 3000"}[i]), "step(int)", "label()", "twice(int)")
					a.shows("label", version)
					a.shows("twice", itoa(5*(i+3)))
				})
				if strings.Contains(said, "SIGPROF") || strings.Contains(said, "SIG6") {
					t.Errorf("%s stopped for hotcraft: %s", name, said)
				}
				if i == 1 {
					d.deleteAll()
				}
			}
			d.run(func() { a.shows("label", "v4") })
			d.breakIn("label")
			d.ignore()
			d.run(func() { a.shows("label", "v4") })
			d.deleteAll()
			d.breakIn("twice")
			d.ignore()
			d.detach()
			a.want(a.next(), "label", "v4", "twice", "25", "bad", "0")
			a.patched(a.edit("main.cpp", `"v4"`, `"v5"`), "label()")
			if st := a.next(); st["label"] != "v5" || st["twice"] != "25" || st["calls"] != st["tick"] {
				t.Errorf("%s: %v", flag, st)
			}
			a.end()
		}
	})
}

func TestDebuggerNoFrames(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O0", "-fomit-frame-pointer"} })
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		d := a.debug(name)
		d.do(map[string]string{"gdb": "break *label", "lldb": "breakpoint set -a label"}[name])
		d.want(d.do("continue"), "label")
		d.ignore()
		d.run(func() {
			if said := a.editBeside("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "a debugger has a breakpoint at the start of label()") {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "label", "v1")
		})
		d.deleteAll()
		d.run(func() {
			a.patched(a.editBeside("main.cpp", `"v2"`, `"v3"`), "label()")
			a.want(a.next(), "label", "v3")
		})
		if runtime.GOARCH == "amd64" {
			for i := range 5 {
				d.do(fmt.Sprintf(map[string]string{"gdb": "break *((long)label+%d)", "lldb": "breakpoint set -a '(long)label+%d'"}[name], i))
				d.ignore()
			}
			d.run(func() { a.want(a.next(), "label", "v3") })
		}
		d.detach()
		a.want(a.next(), "label", "v3")
	})
}

func TestDebuggerHolds(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startBuild(t, "app", "2")
		d := a.debug(name)
		if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "a debugger has stopped the program") {
			t.Fatalf("hotcraft said: %s", said)
		}
		a.says("status", "stopped by a signal or a debugger")
		d.run(func() {
			a.waitLog("✓ patched label()")
			a.shows("label", "v2")
		})

		pid := a.pid()
		if said := a.edit("app.h", "int a, b;", "int a, b, c;"); !strings.Contains(said, "a restart is needed") {
			t.Fatalf("hotcraft said: %s", said)
		}
		a.waitLog("a debugger holds the program")
		a.says("status", "stopped by a signal or a debugger")
		time.Sleep(1500 * time.Millisecond)
		if now := a.pid(); now != pid || !strings.Contains(d.do(map[string]string{"gdb": "info threads", "lldb": "thread list"}[name]), "app") {
			t.Error("the program didn't wait")
		}
		d.detach()
		a.waitLog("● restarted")
		if st := a.next(); st["pid"] == pid {
			t.Errorf("still the old program: %v", st)
		}
	})
}

func (d *debugger) address(function string) uint64 {
	d.t.Helper()
	said := d.do("print (long)" + function)
	m := regexp.MustCompile(`(?m)(\d{6,})$`).FindString(said)
	n := uint64(0)
	if fmt.Sscan(m, &n); n == 0 {
		d.t.Fatalf("where is %s? %s", function, said)
	}
	return n
}

func (d *debugger) breakAtAddress(at uint64) string {
	d.t.Helper()
	return d.do(map[string]string{"gdb": "break *", "lldb": "breakpoint set -a "}[d.name] + fmt.Sprintf("%#x", at))
}

func TestDebuggerOptimised(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		d := a.debug(name)
		start := d.address("other_percent")
		d.breakAtAddress(start)
		d.want(d.do("continue"), "reakpoint 1")
		d.ignore()
		d.run(func() {
			if said := a.edit("more.cpp", "return percent(x);", "return percent(x) + 1;"); !strings.Contains(said, "a debugger has a breakpoint at the start of other_percent(int)") {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "percent", "50/50")
		})
		d.deleteAll()
		d.run(func() {
			a.patched(a.edit("more.cpp", "return percent(x) + 1;", "\n\t__asm__ volatile(\"nop\");\n\treturn percent(x) + 2;"), "other_percent(int)")
			a.want(a.next(), "percent", "50/52")
		})
		if runtime.GOARCH == "amd64" {
			for i := range uint64(5) {
				d.breakAtAddress(start + i)
				d.ignore()
			}
			d.run(func() { a.want(a.next(), "percent", "50/52") })
			d.deleteAll()
		}
		at := a.line("more.cpp", "nop")
		d.breakAt("more.cpp", at)
		said := ""
		for range 2 { // the lines of one() moved, but its code still has the old ones
			if said = d.do("continue"); strings.Contains(said, fmt.Sprintf("more.cpp:%d", at)) {
				break
			}
		}
		d.want(said, "other_percent", fmt.Sprintf("more.cpp:%d", at))
		if x := d.print("x"); x != 50 {
			t.Errorf("x is %d", x)
		}
		d.want(d.do("bt"), "work")
		d.deleteAll()
		d.detach()

		a.switched("deoptimize", "work.cpp")
		a.want(a.next(), "how", "plain/plain")
		at = a.line("work.cpp", "return b.a[1]")
		for try := 1; ; try++ {
			time.Sleep(time.Second) // hotcraft looks whether old code still runs
			d = a.debug(name)
			d.breakAt("work.cpp", at)
			d.want(d.do("continue"), "part", fmt.Sprintf("work.cpp:%d", at))
			if got := []int{d.print("unused"), d.print("b.a[4]"), d.print("limit"), d.print("last") - d.print("counter")}; fmt.Sprint(got) != "[1 5 7 0]" {
				t.Errorf("unused, b.a[4], limit, last - counter are %v", got)
			}
			d.want(d.do("bt"), "uses_part", "work")
			d.deleteAll()
			said := ""
			d.run(func() { said = a.edit("work.cpp", "x * by + (x ^ by) % 3", "x * by + (x ^ by) % 3 + 1000") })
			if strings.Contains(said, "while a debugger is attached") && try < 10 {
				d.detach()
				a.edit("work.cpp", "x * by + (x ^ by) % 3 + 1000", "x * by + (x ^ by) % 3")
				continue
			}
			a.patched(said, "scaled(int, int)")
			break
		}
		at = a.line("work.cpp", "x * by + (x ^ by) % 3")
		d.breakAt("work.cpp", at)
		d.want(d.do("continue"), "scaled", fmt.Sprintf("work.cpp:%d", at))
		if by := d.print("by"); by != 3 {
			t.Errorf("by is %d", by)
		}
		d.deleteAll()
		d.run(func() {
			a.want(a.next(), "scaled", "2035", "how", "plain/plain")
			if runtime.GOOS == "darwin" { // the agent can look at the threads itself there
				a.switched("optimize", "work.cpp")
				return
			}
			a.notSwitched("optimize", "work.cpp", "detach it and try again")
			a.want(a.next(), "scaled", "2035", "how", "plain/plain")
		})
		d.detach()
		if runtime.GOOS != "darwin" {
			a.switched("optimize", "work.cpp")
		}
		a.want(a.next(), "how", "fast/fast", "scaled", "2035")
	})
}

// With frame pointers, the jump is where a debugger's breakpoint doesn't hurt,
// and so is the code that comes back.
func TestDebuggerPutsBack(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := buildWith(t, "app", func(name string) []string {
			if name == "other.cpp" {
				return []string{"-g", "-O2", "-fno-omit-frame-pointer", "-mno-omit-leaf-frame-pointer"}
			}
			return []string{"-g", "-O0"}
		})
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		d := a.debug(name)
		goesOn := func() {
			t.Helper()
			if st := a.next(); st.num("other") != 500+st.num("tick") {
				t.Errorf("other is %s in tick %s", st["other"], st["tick"])
			}
		}
		d.breakIn("other_bump")
		d.want(d.do("continue"), "other_bump")
		d.ignore()
		if !strings.Contains(os.Getenv("CC"), "clang") && runtime.GOOS != "darwin" { // gcc saves the frame pointer later
			d.run(func() {
				a.notSwitched("deoptimize", "other.cpp", "a debugger has a breakpoint at the start of other_bump()")
				goesOn()
			})
			return
		}
		both := func() {
			for _, cmd := range []string{"deoptimize", "optimize"} {
				d.run(func() {
					a.switched(cmd, "other.cpp")
					goesOn()
				})
			}
		}
		both()
		both()
		d.deleteAll()
		d.run(goesOn)
		d.run(func() { a.switched("deoptimize", "other.cpp") })
		d.breakIn("other_bump")
		d.want(d.do("continue"), "other.cpp:")
		d.ignore()
		d.run(func() {
			a.switched("optimize", "other.cpp")
			goesOn()
		})
		d.deleteAll()
		d.run(goesOn)
		d.breakIn("other_bump")
		d.want(d.do("continue"), "other.cpp:")
		d.detach()
		goesOn()
	})
}

// While hcc ran counts, every function starts with a jump, and it goes away with
// the debugger's breakpoints in place.
func TestDebuggerRan(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startProgram(t, "ran")
		first := a.next()
		r := a.ran()
		d := a.debug(name)
		d.do(map[string]string{"gdb": "handle SIGUSR1 nostop noprint pass", "lldb": "process handle SIGUSR1 -s false -n false -p true"}[name])
		for _, f := range []string{"jump", "points", "multiply", "drain"} {
			d.breakIn(f)
			d.ignore()
			d.breakAtAddress(d.address(f) + 4)
			d.ignore()
		}
		list, said := "", ""
		d.run(func() {
			a.button()
			list, said = r.ends("\n")
			a.button()
		})
		if want := a.listed("1"); list != want {
			t.Errorf("got\n%swant\n%s\n%s", list, want, said)
		}
		d.deleteAll()
		d.run(func() { a.want(a.button(), "pid", first["pid"], "points", "30", "lives", "3") })
		d.breakIn("points")
		syscall.Kill(d.pid, syscall.SIGUSR1)
		d.do("continue")
		d.want(d.do("bt"), "points", "button")
		d.deleteAll()
		d.detach()
		a.want(a.button(), "pid", first["pid"], "points", "50", "lives", "3")
	})
}

const holdingProgram = `#include <stdio.h>
#include <unistd.h>

int hooked = 0;
int quick(), crowded();

void hook() {
	return;
}

void hold(const char *path) {
	while (access(path, F_OK) == 0) usleep(1000);
}

int main(int, char **argv) {
	for (;;) {
		__asm__ volatile("nop");
		__asm__ volatile("nop"); // 1
		__asm__ volatile("nop"); // 2
		__asm__ volatile("nop"); // 3
		__asm__ volatile("nop"); // 4
		hold(argv[1]);
		hook();
		printf("pid=%d hooked=%d quick=%d crowded=%d version=1\n", (int)getpid(), hooked, quick(), crowded());
		fflush(stdout);
		usleep(1000);
	}
}
`

const quickFile = `#ifdef __x86_64__
#define FOUR_BYTES __asm__ volatile(".byte 0x0f, 0x1f, 0x40, 0")
#else
#define FOUR_BYTES __asm__ volatile("nop")
#endif
int quick() {
	FOUR_BYTES; // 5
	FOUR_BYTES; // 6
	return 1;
}

int crowded() {
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	__asm__ volatile("nop");
	return 3;
}
`

// Old lines can begin in the middle of a jump.
func TestDebuggerOldLines(t *testing.T) {
	links := []string{"-pie"}
	if runtime.GOOS == "linux" {
		links = append(links, "-no-pie")
	}
	for _, link := range links {
		t.Run(link, func(t *testing.T) {
			eachDebugger(t, func(t *testing.T, name string) { breakOldLines(t, name, link) })
		})
	}
}

func breakOldLines(t *testing.T, name, link string) {
	a := buildFiles(t, map[string]string{"main.cpp": holdingProgram, "quick.cpp": quickFile}, func(f string) []string {
		return map[string][]string{"": {link}, "main.cpp": {"-g", "-O0"}, "quick.cpp": {"-g", "-O2"}}[f]
	})
	held := filepath.Join(a.dir, "held")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, held)
	said := a.edit("quick.cpp", "return 1", "return 2")
	if a.patched(said, "quick()"); strings.Contains(said, "breakpoint") {
		t.Errorf("a needless warning: %s", said)
	}
	said = a.edit("quick.cpp", "return 3", "return 4")
	unsafe := link == "-no-pie" && runtime.GOARCH == "amd64"
	if a.patched(said, "crowded()"); strings.Contains(said, "don't set a breakpoint on old lines of crowded() (quick.cpp:") != unsafe {
		t.Errorf("a breakpoint is unsafe there: %v, but it says %s", unsafe, said)
	}
	if err := os.WriteFile(held, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	a.patched(a.edit("main.cpp", "return;", "hooked = 1;", "version=1", "version=2"), "hook()", "main")
	d := a.debug(name)
	d.breakAt("main.cpp", a.line("main.cpp", "hooked = 1;")+1)
	d.ignore()
	for i := range 6 {
		file := "main.cpp"
		if i >= 4 {
			file = "quick.cpp"
		}
		d.breakAt(file, a.line(file, "// "+itoa(i+1)))
		d.ignore()
	}
	d.run(func() {
		os.Remove(held)
		a.want(a.next(), "hooked", "1", "quick", "2", "version", "2")
	})
	d.deleteAll()
	d.run(func() { a.want(a.next(), "hooked", "1", "quick", "2", "version", "2") })
	d.detach()
	a.patched(a.edit("main.cpp", "version=2", "version=3"), "main")
	a.want(a.next(), "hooked", "1", "quick", "2", "crowded", "4", "version", "3")
}
