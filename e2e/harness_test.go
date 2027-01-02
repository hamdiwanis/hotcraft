// Package e2e runs real programs under hotcraft, edits their sources and
// checks what the running program prints.
package e2e

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var bin string

func TestMain(m *testing.M) {
	bin = os.Getenv("HOTCRAFT_BIN") // set where there is no Go toolchain
	dir, err := os.MkdirTemp("", "hotcraft-e2e-")
	if err != nil {
		panic(err)
	}
	if os.Getenv("HOTCRAFT_CACHE") == "" {
		os.Setenv("HOTCRAFT_CACHE", filepath.Join(dir, "objects"))
	}
	if bin == "" {
		bin = filepath.Join(dir, "hcc")
		if out, err := exec.Command("go", "build", "-o", bin, "../cmd/hcc").CombinedOutput(); err != nil {
			fmt.Printf("%s", out)
			os.Exit(1)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type app struct {
	slow  time.Duration // how long a save leaves the file empty
	t     *testing.T
	dir   string
	cmd   *exec.Cmd
	mu    sync.Mutex
	out   []string  // the program's lines
	log   []string  // hotcraft's lines
	notes []string  // hotcraft's hints about functions that still run old code
	noted []int     // how many notes there were before each line of log
	heard time.Time // when hotcraft last added to log
	idle  []string  // about functions that didn't run, or did later
	fast  []string  // about compiling ahead
	cc    []string  // compile commands
	mode  string
	env   []string      // more of it for hotcraft
	group bool          // hotcraft and the program get a process group, as in a terminal
	done  chan error    // gets hotcraft's exit status, once nothing holds its output open
	over  chan struct{} // closed when hotcraft ended; the program may go on
	cwd   string        // where hotcraft runs; empty for here
	bin   string        // what to run in hotcraft's place, if not empty

	wrote map[string]bool // files that the program may not have
}

// build copies a test program to a temporary folder and compiles it the
// way any project would be: hotcraft's flags are not involved.
func build(t *testing.T, program string) *app {
	t.Helper()
	return buildWith(t, program, func(string) []string { return []string{"-g", "-O0"} })
}

// buildWith builds with other options for each file.
func buildWith(t *testing.T, program string, options func(name string) []string) *app {
	t.Helper()
	return buildFiles(t, sources(t, program), options)
}

func sources(t *testing.T, program string) map[string]string {
	t.Helper()
	files := map[string]string{}
	paths, _ := filepath.Glob("testdata/" + program + "/*")
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(p)] = string(b)
	}
	return files
}

// buildFiles builds with the options for each file, and links with those for "".
func buildFiles(t *testing.T, files map[string]string, options func(name string) []string) *app {
	t.Helper()
	return buildIn(t, tempDir(t), files, options)
}

func buildIn(t *testing.T, dir string, files map[string]string, options func(name string) []string) *app {
	t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	type entry struct {
		Directory string   `json:"directory"`
		File      string   `json:"file"`
		Arguments []string `json:"arguments"`
	}
	var db []entry
	var objs []string
	script := "set -e\ncd '" + dir + "'\n[ ! -e slow ] || sleep 2\n[ ! -e broken ] || { echo this build is broken; exit 3; }\n"
	var wg sync.WaitGroup
	for name, text := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	os.Chtimes(filepath.Join(dir, "main.cpp"), now, now) // hcc prepares the latest first, and most edits are there
	for _, name := range slices.Sorted(maps.Keys(files)) {
		var args []string
		switch filepath.Ext(name) {
		case ".cpp":
			args = []string{env("CXX", "c++"), "-std=c++17"}
		case ".c", ".S":
			args = []string{env("CC", "cc")}
		default:
			continue
		}
		args = append(args, options(name)...)
		if name == "pre.c" {
			args = append(args, a.precompile("pre.h")...)
		}
		args = append(args, "-c", name, "-o", name+".o")
		db = append(db, entry{dir, filepath.Join(dir, name), args})
		objs = append(objs, name+".o")
		script += "[ " + name + ".o -nt " + name + " ] && [ -z \"$(find . -name '*.h' -newer " + name + ".o)\" ] || " + strings.Join(args, " ") + "\n"
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.sh(args...)
		}()
	}
	wg.Wait()
	link := append(append([]string{env("CXX", "c++"), "-g", "-o", "app", "-pthread"}, options("")...), objs...)
	a.sh(link...)
	script += "[ ! -e late ] || { echo; sleep 2; touch *.o; }\n" + strings.Join(link, " ") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "build.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(db)
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return a
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func (a *app) sh(args ...string) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = a.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		a.t.Errorf("%s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func start(t *testing.T, args ...string) *app {
	t.Helper()
	return startProgram(t, "app", args...)
}

func startProgram(t *testing.T, program string, args ...string) *app {
	t.Helper()
	return startMode(t, program, os.Getenv("HOTCRAFT_FAST"), args...)
}

// startMode starts a program with HOTCRAFT_FAST set to mode: "all" prepares
// the faster compile of every file, and edits wait for it. "off" has none.
func startMode(t *testing.T, program, mode string, args ...string) *app {
	t.Helper()
	a := build(t, program)
	a.start(mode, nil, args...)
	return a
}

// startBuild starts a program that hotcraft builds itself when it has to.
func startBuild(t *testing.T, program string, args ...string) *app {
	t.Helper()
	a := build(t, program)
	a.startBuild(args...)
	return a
}

func (a *app) startBuild(args ...string) {
	a.t.Helper()
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, args...)
}

func (a *app) start(mode string, flags []string, args ...string) {
	a.t.Helper()
	a.launch(mode, append([]string{"-p", a.dir}, flags...), append([]string{filepath.Join(a.dir, "app")}, args...)...)
	a.waitLog("watching")
	a.next()
}

var aside = regexp.MustCompile(`still running its old code|still using the old |^hcc · ` + who + `(moved the running|.* goes on in the new code)`)

var ahead = regexp.MustCompile(`^hcc · ` + who + `(saves of |compil(ed|ing) every file once)`)

// late matches a warning about the build, and what follows a patch or a restart.
var late = regexp.MustCompile(`^(hcc !|      |hcc · ` + who + `(waited |pausing threads |build .*, read the new build |started with the changes in |hcc restarts the program itself|.* on disk is still the old build))`)

var idle = regexp.MustCompile(`^hcc · ` + who + `(not run since the patch|now it ran): `)

// who is the name in front of a line, if hcc runs several programs.
const who = `((server|client|app|host)( \d+)?: )?`

// launch runs hotcraft with flags on a program with arguments.
func (a *app) launch(mode string, flags []string, program ...string) {
	a.t.Helper()
	a.begin(mode, append(append(append([]string{"run", "-v"}, flags...), "--"), program...)...)
}

func (a *app) begin(mode string, args ...string) {
	t := a.t
	t.Helper()
	a.mode = mode
	if t.Failed() {
		t.FailNow()
	}
	a.cmd = exec.Command(cmp.Or(a.bin, bin), args...)
	a.cmd.Env = append(append(os.Environ(), "HOTCRAFT_FAST="+mode), a.env...)
	a.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: a.group}
	a.cmd.Dir = a.cwd
	stdout, out, err1 := os.Pipe()
	stderr, log, err2 := os.Pipe()
	a.cmd.Stdout, a.cmd.Stderr = out, log
	if err := errors.Join(err1, err2, a.cmd.Start()); err != nil {
		t.Fatal(err)
	}
	out.Close()
	log.Close()
	var wg sync.WaitGroup
	collect := func(r io.ReadCloser, to *[]string) {
		defer wg.Done()
		defer r.Close()
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			a.mu.Lock()
			// Some kinds of lines come at their own time, and answer no save.
			if aside.MatchString(sc.Text()) {
				a.notes = append(a.notes, sc.Text())
			} else if idle.MatchString(sc.Text()) {
				a.idle = append(a.idle, sc.Text())
			} else if ahead.MatchString(sc.Text()) {
				a.fast = append(a.fast, sc.Text())
			} else if strings.HasPrefix(sc.Text(), "hcc $ ") {
				a.cc = append(a.cc, sc.Text())
			} else {
				*to = append(*to, sc.Text())
				if to == &a.log {
					a.noted = append(a.noted, len(a.notes))
					if strings.HasPrefix(sc.Text(), "hcc ") {
						a.heard = time.Now()
					}
				}
			}
			a.mu.Unlock()
		}
	}
	wg.Add(2)
	go collect(stdout, &a.out)
	go collect(stderr, &a.log)
	a.over = make(chan struct{})
	cmd, done, over := a.cmd, a.done, a.over
	go func() {
		err := cmd.Wait()
		close(over)
		wg.Wait()
		done <- err
	}()
	t.Cleanup(func() {
		cmd.Process.Signal(os.Signal(sigterm))
		select {
		case <-over:
		case <-time.After(5 * time.Second):
			t.Log("hotcraft didn't end when it was asked to")
			cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		if t.Failed() || testing.Verbose() {
			a.mu.Lock()
			t.Logf("hotcraft said:\n%s", strings.Join(slices.Concat(a.log, a.notes, a.idle, a.fast), "\n"))
			if n := len(a.out); n > 0 {
				t.Logf("last output: %s", a.out[n-1])
			}
			a.mu.Unlock()
		}
	})
}

func (a *app) snapshot(which *[]string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), *which...)
}

func wait() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HOTCRAFT_WAIT")); err == nil {
		return d // for slow machines
	}
	if runtime.GOARCH == "amd64" && os.Getenv("HOTCRAFT_BIN") != "" {
		return 60 * time.Second // emulated
	}
	return 15 * time.Second
}

func (a *app) poll(what string, f func() bool) {
	a.t.Helper()
	end, idle := time.Now().Add(wait()), false
	for latest := end.Add(5 * time.Minute); !f(); time.Sleep(5 * time.Millisecond) {
		select {
		case err := <-a.done:
			a.done <- err
			a.t.Fatalf("hotcraft ended (%v) while waiting for %s", err, what)
		default:
		}
		if time.Now().Before(end) {
			continue
		}
		was := idle
		if idle = !a.compiling(); was && idle || time.Now().After(latest) {
			select {
			case <-a.over:
				a.t.Fatalf("hotcraft ended (%v), but not the program, while waiting for %s", a.cmd.ProcessState, what)
			default:
				a.dump()
				a.t.Fatalf("timed out waiting for %s", what)
			}
		} else if idle {
			end = time.Now().Add(wait() / 3)
		}
	}
}

var states = regexp.MustCompile(`(?m)^(State|TracerPid):.*`)

// dump ends hotcraft, which writes down what each goroutine does.
func (a *app) dump() {
	a.t.Helper()
	if a.cmd == nil {
		return
	}
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", a.cmd.Process.Pid))
	a.t.Logf("hotcraft: %q", states.FindAllString(string(b), -1))
	a.cmd.Process.Signal(syscall.SIGABRT)
	select {
	case <-a.over:
	case <-time.After(5 * time.Second): // something has stopped it
	}
}

var compiler = regexp.MustCompile(`(?m)^ *(\d+) +[^Z ]\S* +(\S*/)?(cc|c\+\+|gcc|g\+\+|clang|sh|wrapped)[^/\n]*$`)

// compiling reports whether hotcraft waits for a compiler or a build: on a busy
// machine, that takes its time.
func (a *app) compiling() bool {
	if a.cmd == nil {
		return false
	}
	for range 20 {
		out, _ := exec.Command("ps", "-A", "-o", "ppid=,stat=,comm=").Output()
		for _, m := range compiler.FindAllStringSubmatch(string(out), -1) {
			if m[1] == itoa(a.cmd.Process.Pid) {
				return true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func (a *app) waitLog(text string) string {
	a.t.Helper()
	return a.waitLogFrom(0, text)
}

func (a *app) waitLogFrom(from int, text string) (line string) {
	a.t.Helper()
	a.poll(fmt.Sprintf("hotcraft to say %q", text), func() bool {
		log := a.snapshot(&a.log)
		for i := from; i < len(log); i++ {
			if strings.Contains(log[i], text) {
				line = log[i]
				return true
			}
		}
		return false
	})
	return line
}

// after returns where a line with the text is.
func (a *app) after(from int, text string) int {
	a.t.Helper()
	a.waitLogFrom(from, text)
	return from + slices.IndexFunc(a.snapshot(&a.log)[from:], func(l string) bool { return strings.Contains(l, text) })
}

type state map[string]string

func parse(line string) state {
	st := state{}
	for _, f := range strings.Fields(line) {
		if k, v, ok := strings.Cut(f, "="); ok {
			st[k] = v
		}
	}
	return st
}

func (s state) num(k string) int {
	n, err := strconv.Atoi(s[k])
	if err != nil {
		return -1 << 30
	}
	return n
}

// next returns the next state the program prints from now.
func (a *app) next() state {
	a.t.Helper()
	n := len(a.snapshot(&a.out))
	var st state
	a.poll("the program to print", func() bool {
		out := a.snapshot(&a.out)
		if len(out) < n+2 { // the first may have been under way
			return false
		}
		st = parse(out[len(out)-1])
		return true
	})
	return st
}

// edit replaces text in a source file, waits for hotcraft to handle the
// save, and returns what it said.
func (a *app) edit(file string, pairs ...string) string {
	a.t.Helper()
	p := filepath.Join(a.dir, file)
	b, err := os.ReadFile(p)
	if err != nil {
		a.t.Fatal(err)
	}
	s := string(b)
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(s, pairs[i]) != 1 {
			a.t.Fatalf("%q is in %s %d times", pairs[i], file, strings.Count(s, pairs[i]))
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	a.prepared(file)
	from := a.settled()
	a.save(p, s)
	var said string
	a.poll("hotcraft to handle the save", func() bool {
		log := a.snapshot(&a.log)
		for from < len(log) && late.MatchString(log[from]) {
			from++
		}
		if len(log) == from {
			return false
		}
		for end := time.Now().Add(20 * pause()); ; {
			time.Sleep(pause())
			said = strings.Join(a.snapshot(&a.log)[from:], "\n")
			if !strings.Contains(said, "hcc ✓ patched") || strings.Contains(said, "hcc · waited ") || time.Now().After(end) {
				return true // on a busy machine, the last line comes late
			}
		}
	})
	return said
}

// pause is how long after a line another one may still belong to the same save.
func pause() time.Duration { return wait() / 500 }

// settled waits until hotcraft has said all about what came before, and returns
// where the next line will be. The answer to a save starts there.
func (a *app) settled() (from int) {
	a.t.Helper()
	for end := time.Now().Add(5 * time.Second); a.unannounced() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	a.poll("hotcraft to finish", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		from = len(a.log)
		return time.Since(a.heard) > pause()
	})
	return from
}

var runs = regexp.MustCompile(`^hcc ● .* · pid (\d+)`)

// unannounced reports whether a restarted program already prints, but hotcraft
// hasn't said yet that it runs.
func (a *app) unannounced() bool {
	log, out := a.snapshot(&a.log), a.snapshot(&a.out)
	if len(out) == 0 {
		return false
	}
	pid := parse(out[len(out)-1])["pid"]
	for i, restarts := len(log)-1, false; pid != "" && i >= 0; i-- {
		if m := runs.FindStringSubmatch(log[i]); m != nil {
			return restarts && m[1] != pid
		}
		restarts = restarts || strings.HasPrefix(log[i], "hcc ↻") || strings.HasPrefix(log[i], "hcc › building")
	}
	return false
}

// prepared waits until hotcraft has done what it can for the next save.
func (a *app) prepared(file string) {
	a.t.Helper()
	if ext := filepath.Ext(file); a.mode == "all" && (ext == ".cpp" || ext == ".c") && a.knows(file) {
		a.poll("the faster compile of "+file, func() bool {
			return slices.ContainsFunc(a.snapshot(&a.fast), func(l string) bool { return strings.Contains(l, " "+filepath.Base(file)+" ") })
		})
	}
}

// knows reports whether a file belongs to the program, as far as hotcraft said.
func (a *app) knows(file string) bool {
	return !a.wrote[file] || slices.ContainsFunc(a.snapshot(&a.log), func(l string) bool {
		return strings.Contains(l, " "+filepath.Base(file)+" is new in the program")
	})
}

// patched checks the list of patched functions. A last "*" allows more: a
// compiler may lay out an unrelated function's stack in another order.
func (a *app) patched(said string, funcs ...string) {
	a.t.Helper()
	line, _, _ := strings.Cut(said, "\n")
	if !strings.Contains(line, "✓ patched") {
		a.t.Fatalf("not patched: %s", said)
	}
	list, _, _ := strings.Cut(strings.TrimPrefix(line, "hcc ✓ patched "), " · ")
	list, _, _ = strings.Cut(list, ", and moved ")
	if n := len(funcs) - 1; n >= 0 && funcs[n] == "*" {
		for _, f := range funcs[:n] {
			if !strings.Contains(list, f) {
				a.t.Errorf("patched %q, want %q too", list, f)
			}
		}
		return
	}
	if got, want := list, strings.Join(funcs, ", "); got != want {
		a.t.Errorf("patched %q, want %q", got, want)
	}
}

func (a *app) want(st state, pairs ...string) {
	a.t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if st[pairs[i]] != pairs[i+1] {
			a.t.Errorf("%s=%s, want %s", pairs[i], st[pairs[i]], pairs[i+1])
		}
	}
}

// save writes a file the way many editors do: it empties the file first. For
// a.slow it stays empty.
func (a *app) save(path, text string) {
	a.t.Helper()
	t0 := time.Now()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		a.t.Fatal(err)
	}
	opened := time.Since(t0)
	time.Sleep(a.slow)
	_, err = f.WriteString(text)
	if d := time.Since(t0); d > a.slow+8*time.Millisecond {
		a.t.Logf("slow save of %s: %v to empty it, %v in all", filepath.Base(path), opened, d)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		a.t.Fatal(err)
	}
}

// tryEdit is edit for a program that may end meanwhile.
func (a *app) tryEdit(file, old, new string) {
	a.t.Helper()
	p := filepath.Join(a.dir, file)
	b, err := os.ReadFile(p)
	if err != nil {
		a.t.Fatal(err)
	}
	from := len(a.snapshot(&a.log))
	a.save(p, strings.Replace(string(b), old, new, 1))
	for end := time.Now().Add(wait()); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if len(a.done) > 0 || len(a.snapshot(&a.log)) > from {
			return
		}
	}
	a.t.Fatal("hotcraft neither handled the save nor ended")
}

func itoa(n int) string { return strconv.Itoa(n) }

// turnedAway checks that hotcraft doesn't start, and says why.
func (a *app) turnedAway(want ...string) {
	a.t.Helper()
	select {
	case err := <-a.done:
		a.done <- err
		said := strings.Join(a.snapshot(&a.log), "\n")
		if err == nil || slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(said, w) }) {
			a.t.Errorf("hotcraft ended with %v and said %q, want %q", err, said, want)
		}
		a.done = make(chan error, 1) // the program goes on
	case <-time.After(wait()):
		a.t.Fatal("hotcraft doesn't end")
	}
}
