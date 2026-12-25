package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLarge watches 8,000 files. With HOTCRAFT_LARGE=5000, the program has 5,000
// sources instead of a few, and the log has the numbers of docs/spike-results.md.
func TestLarge(t *testing.T) {
	t.Parallel()
	sources, each := 8, 1000
	if n, err := strconv.Atoi(os.Getenv("HOTCRAFT_LARGE")); err == nil {
		sources, each = n, 1
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	t0 := time.Now()
	generate(a, sources, each)
	t.Logf("%d sources and %d headers, built in %v", sources, sources*each, time.Since(t0).Round(time.Second))

	t0 = time.Now()
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", dir}, dir+"/app")
	a.waitLog("watching")
	took := time.Since(t0)
	t.Logf("start %v, memory %s", took.Round(10*time.Millisecond), memory(a))

	idle := 100.0
	for end := time.Now().Add(wait()); idle > 3; { // it may still prepare something
		if time.Now().After(end) {
			t.Fatalf("hcc uses %.1f%% of a core while nothing happens", idle)
		}
		used, t0 := cpu(a), time.Now()
		time.Sleep(5 * time.Second)
		idle = 100 * float64(cpu(a)-used) / float64(time.Since(t0))
	}
	t.Logf("idle load %.1f%% of a core", idle)

	for i := range 5 {
		lines := len(a.snapshot(&a.log))
		t0 = time.Now()
		a.save(dir+"/src/stray.c", fmt.Sprintf("int stray = %d;\n", i))
		a.waitLogFrom(lines, "stray.c: not part of this program")
		t.Logf("a save was noticed after %v", time.Since(t0).Round(time.Millisecond))
	}
	for i := range 3 {
		lines := len(a.snapshot(&a.log))
		t0 = time.Now()
		a.save(fmt.Sprintf("%s/src/0/%d.h", dir, each-1), fmt.Sprintf("#define V%d %d\n", each-1, 100+i))
		said := a.waitLogFrom(lines, "✓ patched")
		a.poll("the new number", func() bool {
			out := a.snapshot(&a.out)
			return len(out) > 0 && out[len(out)-1] == strconv.Itoa(100+i)
		})
		t.Logf("a save was live after %v: %s", time.Since(t0).Round(time.Millisecond), said)
	}
	t.Logf("memory %s", memory(a))
}

// generate writes and builds a program with as many sources. Each has headers of
// its own, and every 50 are in a folder.
func generate(a *app, sources, each int) {
	t := a.t
	type entry struct {
		Directory string   `json:"directory"`
		File      string   `json:"file"`
		Arguments []string `json:"arguments"`
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	command := func(name string) []string {
		return []string{env("CC", "cc"), "-g", "-O0", "-c", name}
	}
	var db []entry
	var work [][]string
	var objs strings.Builder
	for i := range sources {
		dir := fmt.Sprintf("%s/src/%d", a.dir, i/50)
		if i%50 == 0 {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			work = append(work, append([]string{dir}, command("")[:4]...))
		}
		var b strings.Builder
		for h := i * each; h < (i+1)*each; h++ {
			write(fmt.Sprintf("%s/%d.h", dir, h), fmt.Sprintf("#define V%d %d\n", h, h))
			fmt.Fprintf(&b, "#include \"%d.h\"\n", h)
		}
		fmt.Fprintf(&b, "int f%d(void) { return V%d; }\n", i, (i+1)*each-1)
		name := fmt.Sprintf("%d.c", i)
		write(dir+"/"+name, b.String())
		db = append(db, entry{dir, dir + "/" + name, command(name)})
		work[len(work)-1] = append(work[len(work)-1], name)
		fmt.Fprintf(&objs, "%s/%d.o\n", dir, i)
	}
	write(a.dir+"/src/stray.c", "int stray;\n")
	write(a.dir+"/src/main.c", `#include <stdio.h>
#include <unistd.h>
int f0(void);
int main(void) {
	for (;; usleep(20000)) {
		printf("%d\n", f0());
		fflush(stdout);
	}
}
`)
	for _, name := range []string{"main.c", "stray.c"} {
		db = append(db, entry{a.dir + "/src", a.dir + "/src/" + name, command(name)})
	}
	work = append(work, append([]string{a.dir + "/src"}, command("main.c")...))
	fmt.Fprintf(&objs, "%s/src/main.o\n", a.dir)
	write(a.dir+"/objects", objs.String())
	b, _ := json.Marshal(db)
	write(a.dir+"/compile_commands.json", string(b))

	todo := make(chan []string)
	failed := make(chan error)
	for range runtime.NumCPU() {
		go func() {
			var err error
			for w := range todo {
				c := exec.Command(w[1], w[2:]...)
				c.Dir = w[0]
				if out, e := c.CombinedOutput(); e != nil {
					err = fmt.Errorf("%v: %w\n%s", w[:6], e, out)
				}
			}
			failed <- err
		}()
	}
	for _, w := range work {
		todo <- w
	}
	close(todo)
	for range runtime.NumCPU() {
		if err := <-failed; err != nil {
			t.Error(err)
		}
	}
	a.sh(env("CC", "cc"), "-g", "-o", "app", "@objects")
}

func ps(a *app, what string) string {
	a.t.Helper()
	out, err := exec.Command("ps", "-o", what+"=", "-p", strconv.Itoa(a.cmd.Process.Pid)).Output()
	if err != nil {
		a.t.Fatalf("ps: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func memory(a *app) string {
	kb, _ := strconv.Atoi(ps(a, "rss"))
	return fmt.Sprintf("%d MB", kb>>10)
}

// cpu returns the time that hotcraft computed so far.
func cpu(a *app) time.Duration {
	a.t.Helper()
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", a.cmd.Process.Pid))
		if err != nil {
			a.t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(b), ") ")
		f := strings.Fields(rest)
		user, _ := strconv.Atoi(f[11])
		system, _ := strconv.Atoi(f[12])
		return time.Duration(user+system) * 10 * time.Millisecond
	}
	var total float64
	for _, part := range strings.Split(ps(a, "cputime"), ":") {
		n, _ := strconv.ParseFloat(part, 64)
		total = 60*total + n
	}
	return time.Duration(total * float64(time.Second))
}
