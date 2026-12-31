package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/record"
)

// A run that was interrupted leaves its edits behind, also in files that git
// doesn't know.
func TestPutBack(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"sub/a.c": "int a = 1;\n", "made.c": "int b = 1;\n"}
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	for f, text := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", "sub")
	git("commit", "-qm", "a")
	p := &program{commit: git("rev-parse", "HEAD")}
	ended := make(chan struct{})
	close(ended)
	r := &run{tool: &tool{}, dir: dir, ended: ended}
	for f := range files {
		for _, c := range []change{{f, "= 1", "= 2"}, {f, "= 2", "= 3"}} {
			if _, _, err := r.save([]change{c}, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 2 {
		if err := r.fetch(p, dir); err != nil {
			t.Fatal(err)
		}
		for f, text := range files {
			if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != text {
				t.Errorf("%s is %q", f, b)
			}
		}
	}
}

func TestUnrun(t *testing.T) {
	const note = "hcc · not run since the patch: "
	for says, want := range map[string]bool{
		"hcc ✓ patched f · 5ms\n": false,
		"hcc ✓ patched f · 5ms\n" + note + "f. If it only runs at startup, a restart is needed: type hcc restart\n":                                            true,
		"hcc ✓ patched f, g · 5ms\n" + note + "f. If it only runs at startup, a restart is needed: type hcc restart\n":                                         false,
		"hcc ✓ patched f(int, int), g · 5ms\n" + note + "f(int, int), g. If it only runs at startup, a restart is needed: press Ctrl-\\ or type hcc restart\n": true,
		"hcc ✓ patched f · 5ms\n" + note + "ff. If it only runs at startup, a restart is needed: type hcc restart\n":                                           false,
		"hcc ↻ not patched, a restart is needed: type hcc restart\n" + note + "f. If it only runs at startup, a restart is needed: type hcc restart\n":         false,
	} {
		if got := unrun(says); got != want {
			t.Errorf("%q: %v", says, got)
		}
	}
}

func TestLearned(t *testing.T) {
	const ready = "hcc · compiled every file once: from now on a save only needs its own compile\n"
	for said, want := range map[string]string{
		"hcc ✓ patched f · 5ms\n" + ready: "",
		"hcc ✓ patched f · 5ms\nhcc ↻ a restart is needed\na.c was patched before hcc knew the rest of the program, and that was wrong: f\n": "a wrong patch: a.c was patched",
	} {
		r := &run{tool: &tool{now: true}, log: filepath.Join(t.TempDir(), "log"), ended: make(chan struct{})}
		if err := os.WriteFile(r.log, []byte(said), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := r.learned(); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", said, err)
		}
	}
}

func TestAnswer(t *testing.T) {
	const says = "hcc ↻ main keeps its old code, because it runs until the program ends and can't go on in the new one (line 98 changed); a restart is needed: type hcc restart\n"
	if !answer.MatchString(says) || !strings.HasPrefix(reason(says), "main keeps its old code") {
		t.Errorf("not an answer, or without a reason: %q", reason(says))
	}
}

func TestReason(t *testing.T) {
	const says = "hcc $ cd /tmp && gcc -c a.c\nhcc · waited 5ms for the save\nhcc ↻ not patched, a restart is needed: type hcc restart\n      the layout of player changed\nhcc $ cd /tmp && gcc -c b.c\n"
	if got := reason(says); got != "the layout of player changed" {
		t.Errorf("%q", got)
	}
	if got := reason("hcc ↻ not patched, and a restart doesn't help. The change goes live once this is solved:\n      the program has no f()\n"); got != "the program has no f()" {
		t.Errorf("%q", got)
	}
}

func TestStuck(t *testing.T) {
	const stays = "main keeps its old code, because it runs until the program ends and can't go on in the new one (line 98 changed); a restart is needed: type hcc restart\n"
	const before = "hcc ✓ patched version · 5ms\nhcc ! " + stays
	for says, want := range map[string]bool{
		"hcc · no function changed\n": false,
		"hcc ↻ " + stays:              false,
		"hcc ↻ not patched, a restart is needed: type hcc restart\n      the layout of player changed\n": true,
	} {
		if got := stuck(before, says); got != want {
			t.Errorf("%v after %q", got, says)
		}
	}
	if !stuck("", "hcc ↻ "+stays) {
		t.Error("a new refusal counts")
	}
}

func TestKilled(t *testing.T) {
	dir := t.TempDir()
	hcc := filepath.Join(dir, "hcc")
	script := "#!/bin/sh\nsleep 100 &\necho \"hcc · watching 1 file · pid $!\" | tee hcc.log\nsleep 0.5\nkill -9 $$\n"
	if err := os.WriteFile(hcc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &run{tool: &tool{now: true, hcc: hcc}, dir: dir, p: &program{build: "true", args: func(*run) []string { return nil }, state: func(*run) error { return nil }}}
	if err := r.start(); err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(r.pid, syscall.SIGKILL)
	select {
	case <-r.ended:
	case <-time.After(20 * time.Second):
		t.Fatal("it waits for the program, which goes on without hcc")
	}
	if err := r.healthy(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Errorf("hcc was killed: %v", err)
	}
	r.stop()
	if !poll(5*time.Second, func() bool {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", r.pid))
		return err != nil || strings.Contains(string(b), ") Z ")
	}) {
		t.Error("the program still runs")
	}
}

// On macOS, a build that is recorded starts this tool in place of each compiler.
func TestCompiler(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on macOS")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "tool")
	if out, err := exec.Command("go", "build", "-o", tool, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte("int a;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := record.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	env, err := rec.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer rec.End()
	var link string
	for _, v := range env {
		if list, ok := strings.CutPrefix(v, "PATH="); ok {
			link = filepath.Join(filepath.SplitList(list)[0], "cc")
		}
	}
	cmd := &exec.Cmd{Path: tool, Args: []string{link, "-c", "a.c"}, Dir: dir, Env: append(os.Environ(), env...)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.o")); err != nil {
		t.Error(err)
	}
}
