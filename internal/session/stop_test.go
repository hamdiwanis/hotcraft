package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
)

var errStop = errors.New("stop")

const patience = 2 * time.Minute // the machine may be busy

// slowly has a compiler that hangs for files whose name begins with slow, as
// long as there is a file called hang.
func slowly(t *testing.T, limit time.Duration, files ...string) (s *Session, dir string) {
	t.Helper()
	dir = t.TempDir()
	tmp := filepath.Join(dir, "tmp")
	os.Mkdir(tmp, 0o700)
	write(t, filepath.Join(dir, "hang"), "")
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	compiler := filepath.Join(dir, "compiler")
	write(t, compiler, `#!/bin/sh
cd '`+dir+`'
echo "$*" >> log
case "$*" in */slow*) if [ -e hang ]; then
	sleep 1000 &
	echo $$ $! > pids.new
	mv pids.new pids
	wait
fi ;; esac
exec `+cc+` "$@"
`)
	if err := os.Chmod(compiler, 0o700); err != nil {
		t.Fatal(err)
	}
	s = &Session{tmp: tmp, settings: Settings{CompileLimit: limit}}
	for _, f := range files {
		source := filepath.Join(dir, f)
		write(t, source, "#include <stddef.h>\nint f(int n) { return n + 1; }\n")
		s.units = append(s.units, &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{compiler, "-O0", "-c", source, "-o", "a.o"}}})
	}
	return s, dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appears(t *testing.T, path string) string {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
		if time.Now().After(end) {
			t.Fatalf("no %s", path)
		}
	}
}

func finds(t *testing.T, b *basis, u *unit) {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		b.mu.Lock()
		_, ok := b.found[u]
		b.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s isn't compiled", u.Source)
		}
	}
}

// ended checks that the compiler is gone, with its files.
func ended(t *testing.T, s *Session, dir string) {
	t.Helper()
	for _, p := range strings.Fields(appears(t, filepath.Join(dir, "pids"))) {
		pid, _ := strconv.Atoi(p)
		if out, _ := exec.Command("ps", "-o", "stat=", "-p", p).Output(); len(out) > 0 && out[0] != 'Z' {
			t.Errorf("%d still runs", pid)
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	left, _ := filepath.Glob(filepath.Join(s.tmp, "*"))
	if left = slices.DeleteFunc(left, func(f string) bool { return strings.HasSuffix(f, ".o") || filepath.Base(f) == "empty.h" }); len(left) > 0 { // results are kept
		t.Errorf("left behind: %v", left)
	}
}

func compiles(t *testing.T, dir, file string) int {
	return strings.Count(appears(t, filepath.Join(dir, "log")), "/"+file+" ")
}

func TestStopCompile(t *testing.T) {
	s, dir := slowly(t, 0, "quick.c", "slow.c", "slow2.c", "slow3.c", "slow4.c", "slow5.c", "slow6.c")
	ctx, cancel := context.WithCancelCause(context.Background())
	s.Until(ctx)
	if _, errs := s.compile(s.units[:1]); errs[0] != nil {
		t.Fatal(errs[0])
	}
	go func() {
		appears(t, filepath.Join(dir, "pids"))
		cancel(errStop)
	}()
	_, errs := s.compile(s.units)
	for _, err := range errs[1:] {
		if err != errStop {
			t.Errorf("got %v, want %v", err, errStop)
		}
	}
	ended(t, s, dir)

	os.Remove(filepath.Join(dir, "hang"))
	s.Until(context.Background())
	objs, errs := s.compile(s.units)
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if objs[0].file == nil || objs[1].file == nil {
		t.Error("no result")
	}
	if n := compiles(t, dir, "quick.c"); n != 1 {
		t.Errorf("a file that was done was compiled %d times", n)
	}
}

func TestStopPatch(t *testing.T) {
	s, dir := slowly(t, 0, "slow.c")
	s.exe = newModule("", &image.Image{})
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		appears(t, filepath.Join(dir, "pids"))
		cancel(ErrStale)
	}()
	if res, err := s.Patch(ctx, map[string]bool{s.units[0].Source: true}, func() bool { return true }); err != ErrStale || res != nil {
		t.Errorf("got %v, %v", res, err)
	}
	ended(t, s, dir)
}

// A newer save needs what Learn finds out too, so only a signal stops that.
func TestStopLearn(t *testing.T) {
	rounds := []bool{false, true}
	for i := 0; i < len(rounds); i++ {
		behind := rounds[i]
		s, dir := slowly(t, 0, "quick.c", "slow.c")
		s.settings.Jobs = 2 // the slow file must not hold the only place
		s.exe, s.disk = newModule("", &image.Image{}), &disk{}
		s.Until(t.Context())
		t.Cleanup(func() { s.Close() })
		b := newBasis()
		b.add(s.units)
		s.basis = b
		if behind {
			s.explore()
			appears(t, filepath.Join(dir, "pids"))
		}
		ctx, stop := context.WithCancelCause(t.Context())
		save, newer := Newer(ctx)
		undo := s.Until(save)
		done, began := make(chan error, 1), time.Now()
		go func() { done <- s.Learn() }()
		appears(t, filepath.Join(dir, "pids"))
		newer()
		select {
		case err := <-done:
			t.Fatalf("behind %v: a newer save stopped it: %v", behind, err)
		case <-time.After(300 * time.Millisecond):
		}
		finds(t, b, s.units[0])
		stop(errStop)
		if err := <-done; err != errStop {
			t.Fatalf("behind %v: got %v, want %v", behind, err, errStop)
		}
		undo()
		if !behind {
			ended(t, s, dir)
		}
		if n := compiles(t, dir, "quick.c"); n != 1 {
			t.Errorf("behind %v: %d compiles of a file that was done", behind, n)
		}

		os.Remove(filepath.Join(dir, "hang"))
		if behind {
			pids := strings.Fields(appears(t, filepath.Join(dir, "pids")))
			sleeper, _ := strconv.Atoi(pids[1])
			syscall.Kill(sleeper, syscall.SIGKILL)
		}
		if err := s.Learn(); err != nil || s.basis != nil || s.units[1].last.file == nil {
			t.Errorf("behind %v: the next time: %v", behind, err)
		}
		n := compiles(t, dir, "slow.c")
		if behind && n == 2 && time.Since(began) > child.Grace && len(rounds) < 7 {
			rounds = append(rounds, behind) // a compile that sleeps for so long counts as starved
			continue
		}
		if (n == 1) != behind {
			t.Errorf("behind %v: %d compiles of the slow file", behind, n)
		}
	}
}

func TestCompileLimit(t *testing.T) {
	s, dir := slowly(t, 300*time.Millisecond, "slow.c")
	s.Until(context.Background())
	u := s.units[0]
	src, _ := os.ReadFile(u.Source)
	s.faster.ready = map[string]*fast{u.key: {preamble: compdb.Preamble(string(src)), header: filepath.Join(s.tmp, "p", "h.h")}}
	_, errs := s.compile(s.units)
	var ce *CompileError
	if !errors.As(errs[0], &ce) || ce.Output != "slow.c: the compiler wasn't done after 0.3 seconds, so hcc stopped it. compile_limit in hotcraft.json sets how long it may take" {
		t.Errorf("got %v", errs[0])
	}
	ended(t, s, dir)
	if n := compiles(t, dir, "slow.c"); n != 1 {
		t.Errorf("tried %d times", n)
	}
	if s.faster.ready[u.key] != nil {
		t.Error("the next save tries the same again")
	}

	os.Remove(filepath.Join(dir, "hang"))
	s.settings.CompileLimit = time.Hour
	if _, errs = s.compile(s.units); errs[0] != nil {
		t.Error(errs[0])
	}
}

func TestStopHeader(t *testing.T) {
	s, dir := slowly(t, 0, "a.c")
	u := s.units[0]
	u.PCH, u.Args = filepath.Join(dir, "all.h"), append(u.Args, "-I"+dir+"/slow")
	write(t, u.PCH, "int g(void);\n")
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		appears(t, filepath.Join(dir, "pids"))
		cancel(errStop)
	}()
	if _, err := s.header(ctx, u); err != errStop {
		t.Errorf("got %v, want %v", err, errStop)
	}
	ended(t, s, dir)

	s.settings.CompileLimit = 300 * time.Millisecond
	var ce *CompileError
	if _, err := s.header(t.Context(), u); !errors.As(err, &ce) || !ce.Slow || !strings.HasPrefix(ce.Output, "all.h: ") {
		t.Errorf("got %v", err)
	}

	os.Remove(filepath.Join(dir, "hang"))
	s.settings.CompileLimit = 0
	s.pchs.again()
	if _, err := s.header(t.Context(), u); err != nil {
		t.Error(err)
	}
}

func TestInWords(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Minute: "10 minutes", time.Minute: "1 minute", 90 * time.Second: "90 seconds", time.Second: "1 second", 1500 * time.Millisecond: "1.5 seconds"} {
		if got := inWords(d); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// A statically linked program never loads the agent.
func TestStopStart(t *testing.T) {
	dir := t.TempDir()
	source, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	write(t, source, "#include <unistd.h>\nint main(void) { for (;;) pause(); }\n")
	if out, err := exec.Command("cc", "-static", "-o", exe, source).CombinedOutput(); err != nil {
		t.Skipf("no static programs here: %s", out)
	}
	d, err := openDisk(exe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Library(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := &Session{tmp: dir, exe: newModule("", &image.Image{}), disk: d, visit: &Visit{}}
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(500*time.Millisecond, func() { cancel(errStop) })
	start := time.Now()
	if err := s.Start(ctx, []string{exe}); err != ErrEnded && err != errStop {
		t.Errorf("got %v", err)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("it took %v", d)
	}
	if s.Cmd != nil && len(s.Done) == 0 {
		t.Error("the program still runs")
	}
}

// loosely starts a game whose compiler waits, as long as there is a file called
// hang, before it makes assembly code: hcc needs that to move a loop.
func loosely(t *testing.T, text string, args ...string) *game {
	t.Helper()
	dir, cc := t.TempDir(), cmp.Or(os.Getenv("CC"), "cc")
	compiler := filepath.Join(dir, "cc")
	write(t, compiler, `#!/bin/sh
case " $* " in *" -S "*) while [ -e '`+dir+`/hang' ]; do echo > '`+dir+`/hangs'; sleep 0.02; done ;; esac
exec `+cc+` "$@"
`)
	if err := os.Chmod(compiler, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC", compiler)
	g := startText(t, text, args...)
	write(t, filepath.Join(dir, "hang"), "")
	return g
}

const wider = "say(\"%[1]s one\");|volatile long a = 1, b = 2, c = 3; say(a + b == c ? \"%[1]s two\" : \"\");"

func TestStopMove(t *testing.T) {
	g := loosely(t, rounds)
	old, new, _ := strings.Cut(fmt.Sprintf(wider, "main"), "|")
	g.round("main one")
	hangs := filepath.Dir(os.Getenv("CC")) + "/hangs"
	if runtime.GOARCH == "arm64" { // needs no assembly code, as it can't move the variables of a running call
		write(t, hangs, "")
	}
	g.write("main.c", strings.Replace(rounds, old, new, 1))
	files := map[string]bool{filepath.Join(g.dir, "main.c"): true}
	ctx, newer := Newer(t.Context())
	go func() {
		appears(t, hangs)
		newer()
	}()
	if r, err := g.Patch(ctx, files, nil); err != ErrStale || r != nil {
		t.Fatalf("got %+v, %v", r, err)
	}
	g.round("main one")

	os.Remove(filepath.Dir(hangs) + "/hang")
	if r := g.save(old, new); r.Stays != "" || !slices.Equal(r.Patched, []string{"main"}) {
		t.Fatalf("%+v: %v", r, r.Why)
	}
	g.round("main one")
	g.round("main two")
}

// Once the program has changed, a newer save has to wait for the rest.
func TestNewerTooLate(t *testing.T) {
	if runtime.GOARCH == "arm64" { // no compile follows there that could wait, so the newer save comes at every moment
		newerAnytime(t)
		return
	}
	const loop = "for (long a = 4;;) {\n\t\tgate();\n\t\t"
	text := strings.Replace(rounds, "for (;;) {\n\t\tgate();\n\t\tsay(\"play", loop+"say(a != 4 ? \"\" : \"play", 1)
	g := loosely(t, text, "play")
	hangs := filepath.Dir(os.Getenv("CC")) + "/hangs"
	g.round("play one")
	g.write("main.c", strings.NewReplacer(loop, "long b, c; "+loop+"b = 5; c = 6; ", "a != 4 ? \"\" : \"play one", "a + b + c != 15 ? \"\" : \"play two").Replace(text))
	ctx, newer := Newer(t.Context())
	go func() {
		appears(t, hangs)
		newer()
		time.Sleep(200 * time.Millisecond)
		os.Remove(filepath.Dir(hangs) + "/hang")
	}()
	r, err := g.Patch(ctx, map[string]bool{filepath.Join(g.dir, "main.c"): true}, nil)
	if err != nil || !slices.Equal(r.Patched, []string{"play"}) {
		t.Fatalf("got %+v, %v", r, err)
	}
	appears(t, hangs)
	if _, err := g.function("play").live.loose(); err != nil {
		t.Error(err)
	}
	g.round("play one")
	g.round("play two")
}

func newerAnytime(t *testing.T) {
	g := startText(t, rounds, "play")
	files := map[string]bool{filepath.Join(g.dir, "main.c"): true}
	g.round("play one")
	was, stopped, late := "one", 0, 0
	for n := 0; late < 5; n++ {
		if n == 1000 {
			t.Fatalf("a newer save stopped all %d", stopped)
		}
		is := fmt.Sprint("n", n)
		g.write("main.c", strings.Replace(rounds, `say("play one");`, fmt.Sprintf(`volatile long b = 5, c = %d; say(b + c == %d ? "play %s" : "");`, n, n+5, is), 1))
		ctx, newer := Newer(t.Context())
		timer := time.AfterFunc(time.Duration(n)*2*time.Millisecond, newer)
		r, err := g.Patch(ctx, files, nil)
		came := !timer.Stop()
		switch {
		case err == ErrStale && r == nil:
			stopped++
			g.round("play " + was)
			continue
		case err != nil || !slices.Equal(r.Patched, []string{"play"}) || r.Stays != "":
			t.Fatalf("%d: got %+v, %v", n, r, err)
		case came:
			late++
		case late == 0:
			t.Fatalf("%d: it was done before the newer save came", n)
		default:
			late = 5
		}
		g.round("play " + was)
		g.round("play " + is)
		was = is
	}
	if stopped == 0 {
		t.Error("no save was stopped")
	}
}
