package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

var several = map[string]string{
	"shared.h": "struct pair { int a, b; };\nint step(void); int other(void); void play(void);\n",
	"step.c": `#include "shared.h"
static int calls;
int limit = 10;
static int twice(int x) { return 2 * x; }
__attribute__((weak)) int soft(void) { return 0; }
int step(void) { return twice(++calls) + 1 + soft(); }
`,
	"old.h":   "#define OLD 0\n",
	"other.c": "#include \"shared.h\"\nint other(void) { return 7; }\n",
	"play.c": `#include <stdio.h>
#include <unistd.h>
#include "shared.h"
static int parent;
static void gate(void) {
	if (!parent) parent = getppid();
	for (; unlink("go"); usleep(1000)) if (getppid() != parent) _exit(0);
}
static void say(int a, int b) { FILE *f = fopen("out", "a"); fprintf(f, "%d %d\n", a, b); fclose(f); }
void play(void) {
	for (;;) {
		gate();
		say(step(), other());
	}
}
`,
	"unity.c": "#include \"part.cc\"\nint unity(void) { return 1 + part(); }\n",
	"part.cc": "static int part(void) { return 2; }\n",
	"twice.c": "#ifndef NAME\n#define NAME one\n#endif\nint NAME(void) { return 1; }\n",
	"macro.c": "#define NAME two\n#define OTHER \"twice.c\"\n#include OTHER\n",
	"main.c":  "#include <unistd.h>\n#include \"shared.h\"\nint main(int argc, char **argv) { if (chdir(argv[1])) return 1; play(); }\n",
}

// startEarly runs a program of several files. The compiles of main.c and other.c
// last until release.
func startEarly(t *testing.T) (g *game, release func()) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g = &game{t: t, dir: dir}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	held, slow, exe := filepath.Join(dir, "held"), filepath.Join(dir, "slow"), filepath.Join(dir, "app")
	g.write("slow", "#!/bin/sh\ncase \"$*\" in *main.c*|*other.c*) while [ -e "+held+" ]; do sleep 0.05; done;; esac\nexec "+cc+" \"$@\"\n")
	if err := os.Chmod(slow, 0o755); err != nil {
		t.Fatal(err)
	}
	var db []map[string]string
	link := []string{"-o", exe}
	for n, text := range several {
		if g.write(n, text); !strings.HasSuffix(n, ".c") {
			continue
		}
		db = append(db, map[string]string{"directory": dir, "file": n, "command": slow + " -g -c " + n + " -o " + n + ".o"})
		link = append(link, n+".o")
	}
	for _, e := range db {
		if out, err := exec.Command("sh", "-c", "cd "+dir+" && "+e["command"]).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	cmd := exec.Command(cc, link...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := json.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	g.write("late.h", "#define LATE 1\n")
	time.Sleep(30 * time.Millisecond)
	g.write("compile_commands.json", string(b))
	g.write("held", "")
	release = func() { os.Remove(held) }
	if g.Session, err = Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), exe, Settings{Jobs: 3}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	t.Cleanup(release)
	g.Rebuilds = true
	if err := g.Start(context.Background(), []string{exe, dir}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Cmd.Process.Kill()
		<-g.Done
	})
	return g, release
}

// edit saves a file with some of its text replaced.
func (g *game) edit(name string, pairs ...string) map[string]bool {
	g.t.Helper()
	text := strings.NewReplacer(pairs...).Replace(several[name])
	if len(pairs) > 0 && text == several[name] {
		g.t.Fatalf("no %q in %s", pairs[0], name)
	}
	time.Sleep(30 * time.Millisecond)
	g.write(name, text)
	return map[string]bool{filepath.Join(g.dir, name): true}
}

func (g *game) patched(files map[string]bool, want ...string) {
	g.t.Helper()
	r, err := g.Patch(context.Background(), files, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	if g.basis != nil && len(g.basis.early) == 1 && r.Compile < 5*time.Millisecond {
		g.t.Errorf("no compiler is done after %v", r.Compile)
	}
	if !slices.Equal(r.Patched, want) {
		g.t.Errorf("patched %q, want %q", r.Patched, want)
	}
}

func TestAlone(t *testing.T) {
	g, release := startEarly(t)
	early := func(n int) {
		t.Helper()
		if g.basis == nil || len(g.basis.early) != n {
			t.Fatal("it waited for the other files")
		}
	}
	g.round("3 7")
	g.patched(g.edit("step.c", "+ 1", "+ 100"), "step")
	early(1)
	g.round("104 7")
	g.patched(g.edit("step.c", "+ 1", "+ 100", "2 *", "3 *"), "twice")
	early(2)
	g.round("109 7")
	g.patched(g.edit("step.c"), "step", "twice")
	early(3)
	g.round("9 7")
	g.patched(g.edit("step.c", "+ 1", "+ 200 * other()"), "step")
	early(4)
	if n := g.Left(); n != 0 {
		t.Errorf("waits for %d files", n)
	}

	release()
	rooms := g.Rooms()
	if err := g.Learn(); err != nil {
		t.Fatal(err)
	}
	if now := g.Rooms(); !slices.Equal(now, rooms) {
		t.Errorf("the memory was %+v, and is %+v", rooms, now)
	}
	g.round("1410 7")
	g.patched(g.edit("other.c", "7", "8"), "other")
	g.patched(g.edit("step.c", "+ 1", "+ 200 + more()", "int step", "int more(void) { return 1000; }\nint step"), "step")
	g.round("1212 8")
	g.patched(g.edit("step.c"), "step")
	g.round("15 8")
}

func TestAloneNot(t *testing.T) {
	g, release := startEarly(t)
	for _, c := range [][]string{
		{"step.c", "limit = 10", "limit = 11"},
		{"step.c", "int step", "int more(void) { return 1; }\nint step"},
		{"step.c", "int step", "int more;\nint step"},
		{"step.c", "static int calls", "static long calls"},
		{"step.c", "static int calls", "static unsigned calls", "+ 1", "+ 2"},
		{"step.c", "return 0", "return 1"},
		{"step.c", "+ 1", "+ getppid()", "int step", "int getppid(void);\nint step"},
		{"step.c", "static int twice", "int twice"},
		{"step.c", "#include \"shared.h\"", "#include \"shared.h\"\n#include \"late.h\"", "+ 1", "+ 1 + LATE"},
		{"step.c", "#include \"shared.h\"", "#include \"shared.h\"\n#include \"old.h\"", "+ 1", "+ 1 + 2 + OLD"},
		{"unity.c", "1 +", "3 +"},
		{"twice.c", "return 1", "return 2"},
		{"play.c", "say(step()", "say(1 + step()"},
		{"play.c", "gate();", "gate(); gate();"},
	} {
		files := g.edit(c[0], c[1:]...)
		units := g.touches(files)
		if len(units) != 1 {
			t.Fatalf("%q: %d units", c, len(units))
		}
		made, err := g.sideBySide(files, units, nil)
		if err != nil {
			t.Fatalf("%q: %v", c, err)
		}
		if res, done, err := g.alone(files, units, made, nil); done || err != nil || len(g.basis.early) > 0 {
			t.Errorf("%q: %+v %v", c, res, err)
		}
		g.basis.mu.Lock()
		first := g.basis.found[units[0]].file
		g.basis.mu.Unlock()
		if u := units[0]; u.pending || u.edited || u.last.file != nil && u.last.file != first {
			t.Errorf("%q left something behind", c)
		}
		g.edit(c[0])
	}

	units := g.units
	for text, want := range map[string]bool{"#include \"shared.h\"\n": true, "#include OTHER\n": false} {
		v := &unit{Entry: compdb.Entry{Source: filepath.Join(g.dir, fmt.Sprint(want, ".c"))}} // the program doesn't describe it
		g.basis.texts[v.Source] = []byte(text)
		g.units = append(slices.Clone(units), v)
		if got := g.simple(g.touches(g.edit("step.c"))[0]); got != want {
			t.Errorf("with %q: %v", text, got)
		}
	}
	g.units = units

	files := g.edit("step.c", "return 0", "return 5")
	done := make(chan error)
	go func() {
		_, err := g.Patch(context.Background(), files, nil)
		done <- err
	}()
	for end := time.Now().Add(20 * time.Second); g.Left() != 2 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if n := g.Left(); n != 2 {
		t.Errorf("waits for %d files, want 2", n)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	g.round("8 7")
}

// What went in before the other files were known is checked afterwards.
func TestConfirm(t *testing.T) {
	g, release := startEarly(t)
	g.patched(g.edit("step.c", "+ 1", "+ 100"), "step")
	g.basis.early[0].patch.Code[0] ^= 1
	release()
	var re *link.Restart
	if _, err := g.Watch(); !errors.As(err, &re) {
		t.Errorf("watched: %v", err)
	}
	select {
	case <-g.Learned():
	default:
		t.Error("nobody is told to look")
	}
	if err := g.Learn(); !errors.As(err, &re) || !strings.Contains(err.Error(), "step.c was patched before hcc knew the rest of the program, and that was wrong: it needs other code") {
		t.Errorf("%v", err)
	}
	if _, err := g.Patch(context.Background(), g.edit("step.c", "+ 1", "+ 200"), nil); !errors.As(err, &re) {
		t.Errorf("the next save: %v", err)
	}
}

// A save or a restart that stops the check doesn't mean that the patch was wrong.
func TestConfirmStopped(t *testing.T) {
	g, release := startEarly(t)
	g.patched(g.edit("step.c", "+ 1", "+ 100"), "step")
	early, left := g.basis.early, g.exe.left()
	release()
	if err := g.Learn(); err != nil {
		t.Fatal(err)
	}
	for src, p := range g.exe.parts {
		p.other = filepath.Base(src) != "step.c" // so this one is compiled for the check
	}
	ctx, newer := Newer(context.Background())
	newer()
	defer g.Until(ctx)()
	if err := g.confirm(&basis{early: early}, left); err != nil && strings.Contains(err.Error(), ErrStale.Error()) {
		t.Error(err)
	}
	util := g.disk.in[slices.IndexFunc(g.disk.in, func(e *member) bool { return filepath.Base(e.Source) != "step.c" })]
	g.Doubt(map[string]bool{util.Source: true}, nil, time.Time{}, nil)
	if why := g.misfits(g.exe, util, util.of.last); why != "" {
		t.Error(why)
	}
}

// A header that is saved and put back needs new precompiled headers both times.
func TestFasterAfterUndo(t *testing.T) {
	t.Setenv("HOTCRAFT_FAST", "all")
	g, release := startEarly(t)
	release()
	if err := g.Learn(); err != nil {
		t.Fatal(err)
	}
	u := g.units[slices.IndexFunc(g.units, func(u *unit) bool { return filepath.Base(u.Source) == "step.c" })]
	fast := func(when string) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if f, _ := g.usable(u); f != nil {
				return
			}
		}
		t.Fatalf("no faster compile %s", when)
	}
	fast("at the start")
	for _, pairs := range [][]string{{"struct pair", "enum { EXTRA = 1 };\nstruct pair"}, nil} {
		if _, err := g.Patch(context.Background(), g.edit("shared.h", pairs...), nil); err != nil && !errors.Is(err, ErrNothing) {
			t.Fatal(err)
		}
		fast(fmt.Sprintf("after %q", pairs))
	}
}
