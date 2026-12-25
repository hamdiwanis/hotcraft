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
}

func eachDebugger(t *testing.T, f func(t *testing.T, name string)) {
	t.Parallel()
	for _, name := range []string{"gdb", "lldb"} {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LookPath(name); err != nil {
				t.Skip(name + " isn't installed")
			}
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
	time.Sleep(100 * time.Millisecond)
	f()
	syscall.Kill(d.pid, syscall.SIGINT)
	return d.answer(from, mark)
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
	return d.do(map[string]string{"gdb": "break ", "lldb": "breakpoint set -y "}[d.name] + fmt.Sprintf("%s:%d", file, line))
}

func (d *debugger) breakIn(function string) string {
	d.t.Helper()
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
		a := start(t, "app")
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
			said := d.do("step") + d.do("step") + d.do("step")
			d.want(said, "step (x=", "int doubled = x * 2;")
		}

		d.run(func() { a.patched(a.edit("other.cpp", "counter += 1;", "counter += 20;"), "other_bump()") })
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

// ignore makes the last breakpoint count its hits without stopping.
func (d *debugger) ignore() {
	d.t.Helper()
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

func TestDebuggerOrders(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		for _, flag := range []string{"-g", "-fcf-protection=none"} {
			if flag != "-g" && runtime.GOARCH != "amd64" {
				continue
			}
			a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O0", flag} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, "2")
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
					a.patched(a.edit("main.cpp", `"`+was+`"`, `"`+version+`"`, "return x * "+itoa(i+2), "return x * "+itoa(i+3), []string{"counter += 1;", "x > 1000", "x > 2000"}[i], []string{"counter += 1; if (x > 1000) calls = 0;", "x > 2000", "x > 3000"}[i]), "step(int)", "label()", "twice(int)")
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
			if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "a debugger has a breakpoint at the start of label()") {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "label", "v1")
		})
		d.deleteAll()
		d.run(func() {
			a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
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
		d.run(func() {
			a.waitLog("✓ patched label()")
			a.shows("label", "v2")
		})

		pid := a.pid()
		if said := a.edit("app.h", "int a, b;", "int a, b, c;"); !strings.Contains(said, "a restart is needed") {
			t.Fatalf("hotcraft said: %s", said)
		}
		a.waitLog("a debugger holds the program")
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
