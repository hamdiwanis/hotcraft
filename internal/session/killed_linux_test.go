package session

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/attach"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const killedProgram = `
#include "hotcraft.h"
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

static char trace[1 << 12];

static void say(const char *format, ...) {
	size_t n = strlen(trace);
	va_list args;
	va_start(args, format);
	vsnprintf(trace + n, sizeof trace - n, format, args);
	va_end(args);
}

#define VALUE 1
#define F(n) int f##n() { return VALUE; }
#define EACH(X) X(0) X(1) X(2) X(3) X(4) X(5) X(6) X(7) X(8) X(9) X(10) X(11) X(12) X(13) X(14) X(15)
EACH(F)

HOTCRAFT_BEFORE_PATCH(a) { say("a%d,", f0()); }
HOTCRAFT_AFTER_PATCH(b) { say("b%d:%d,", f0(), patch->failed); }
HOTCRAFT_AFTER_PATCH(c) { say("c%d:%d;", f0(), patch->failed); }

static unsigned long calls[8];

extern "C" int whole(), other();
#ifdef __x86_64__
// Their first instruction takes as many bytes as a jump with a prefix, and no
// thread can be in the middle of one.
asm(".text\n"
    ".p2align 4\n.globl whole\nwhole: .byte 0x40\nmovl $0x7fffffff, %eax\nret\n"
    ".p2align 4\n.globl other\nother: movl $0x7fffffff, %eax\nret\n");
#else
int whole() { return 0x7fffffff; }
int other() { return 0x7fffffff; }
#endif

static void *busy(void *arg) {
	nice(10); // only this thread, so that hcc gets a turn
	unsigned long *n = (unsigned long *)arg;
#define CALL(n) + f##n()
	for (;; ++*n)
		if ((EACH(CALL)) < 16 || whole() != 0x7fffffff) _exit(9);
}

int main() {
	pthread_t t;
	other();
	for (int i = 0; i < 4; i++) pthread_create(&t, 0, busy, &calls[i]);
	for (int tick = 0;; tick++) {
		printf("%d %d %lu %lu %lu %lu %s|\n", (int)getpid(), f0(), calls[0], calls[1], calls[2], calls[3], trace);
		fflush(stdout);
		hotcraft_frame();
		usleep(1000);
	}
}
`

func TestMain(m *testing.M) {
	if moment, dir, ok := strings.Cut(os.Getenv("KILLED_TEST"), " "); ok {
		fmt.Fprintln(os.Stderr, "failed:", patchUntil(moment, dir))
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func reached() {
	fmt.Fprintln(os.Stderr, "now")
	select {}
}

// slow is a Pauser that stays at one moment of a patch, or of the change after
// it that moves a loop.
type slow struct {
	pause.Pauser
	moment string
}

func (p *slow) Do(busy pause.Busy, f func() error) (time.Duration, error) {
	at := func(moment string) {
		if p.moment == moment {
			reached()
		}
	}
	at("held")
	d, err := p.Pauser.Do(busy, func() error {
		at("stopped")
		err := f()
		at("written")
		return err
	})
	at("patched")
	if err == nil {
		p.moment = strings.TrimPrefix(p.moment, "moving-")
	}
	return d, err
}

// absent is a Pauser that has been killed: nothing stands still any more.
type absent struct{ pause.Pauser }

func (absent) Do(_ pause.Busy, f func() error) (time.Duration, error) { return 0, f() }

// withoutStop writes a jump and takes it away while the program runs.
func (s *Session) withoutStop() error {
	from, err := s.Conn.Dlsym("whole")
	if err != nil {
		return err
	}
	to, err := s.Conn.Dlsym("other")
	if err != nil {
		return err
	}
	size := s.exe.prog.JumpSize
	code, err := s.Conn.Read(from, size+size%4)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "now")
	was := [][2]uint64{{from, word(code)}}
	for n := 0; ; n++ {
		jump := [][2]uint64{{from, agent.Prefixed(to, n%2*int(size%4))}}
		_, err := s.Conn.Redirect(agent.Code{Jumps: jump}, size, absent{}, &s.fallback, nil)
		if err == nil {
			_, err = s.Conn.Redirect(agent.Code{Back: was}, size, absent{}, &s.fallback, nil)
		}
		if err != nil {
			return err
		}
	}
}

// patchUntil starts the program and patches it until it is killed.
func patchUntil(moment, dir string) error {
	ctx := context.Background()
	src := filepath.Join(dir, "main.cpp")
	s, err := Prepare(ctx, dir, filepath.Join(dir, "app"), Settings{})
	if err != nil {
		return err
	}
	if err := s.Start(ctx, []string{filepath.Join(dir, "app")}); err != nil {
		return err
	}
	change := func(old, new string) ([][2]uint64, error) {
		if err := os.WriteFile(src, []byte(strings.Replace(killedProgram, old, new, 1)), 0o644); err != nil {
			return nil, err
		}
		r, err := s.Patch(ctx, map[string]bool{src: true}, nil)
		if err != nil {
			return nil, err
		}
		return r.Jumps, nil
	}
	if moment == "watching" {
		reached()
	}
	if moment == "absent" {
		return s.withoutStop()
	} else if moment != "signals" {
		s.pauser = &slow{s.pauser, moment}
	} else {
		s.pauser = nil
	}
	if strings.HasPrefix(moment, "moving-") {
		_, err := change("getpid(), f0()", "getpid(), f0() + 1")
		return err
	}
	two, err := change("VALUE 1", "VALUE 2")
	if err != nil {
		return err
	}
	three, err := change("VALUE 1", "VALUE 3")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "now")
	for n := 0; ; n++ {
		if _, err := s.Redirect([][][2]uint64{two, three}[n%2]); err != nil {
			return fmt.Errorf("after %d times: %w", n, err)
		}
	}
}

// orphan is a program that another hotcraft has started.
type orphan struct {
	t       *testing.T
	pid     int
	process *os.Process // another program may have its number once it has ended

	mu   sync.Mutex
	last []string // what it printed
}

func buildOrphan(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	include, _ := filepath.Abs("../../include")
	compile := fmt.Sprintf("%s -g -O0 -falign-functions=16 -pthread -I%s -c main.cpp -o main.o", cxx, include)
	db := fmt.Sprintf(`[{"directory":%q,"file":"main.cpp","command":%q}]`, dir, compile)
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "main.cpp"), []byte(killedProgram), 0o644),
		os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte(db), 0o644)); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("sh", "-c", compile+" && "+cxx+" -pthread -rdynamic main.o -o app")
	build.Dir = dir
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return dir
}

// killedAt has another hotcraft start the program, and kills it at a moment.
func killedAt(t *testing.T, dir, moment string, later time.Duration) *orphan {
	t.Helper()
	src, old := filepath.Join(dir, "main.cpp"), time.Now().Add(-time.Hour)
	if err := errors.Join(os.WriteFile(src, []byte(killedProgram), 0o644), os.Chtimes(src, old, old)); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	other := exec.Command(os.Args[0])
	other.Env = append(os.Environ(), "KILLED_TEST="+moment+" "+dir, "HOTCRAFT_FAST=off")
	other.Stdout = w
	said, err := other.StderrPipe()
	if err == nil {
		err = other.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	o := &orphan{t: t}
	begun := make(chan bool)
	go func() {
		defer r.Close()
		for sc := bufio.NewScanner(r); sc.Scan(); {
			o.mu.Lock()
			o.last = strings.Fields(sc.Text())
			o.mu.Unlock()
			if o.pid == 0 {
				o.pid, _ = strconv.Atoi(o.last[0])
				o.process, _ = os.FindProcess(o.pid)
				close(begun)
			}
		}
	}()
	line, _ := bufio.NewReader(said).ReadString('\n')
	if line == "now\n" {
		<-begun
		t.Cleanup(func() { o.process.Kill() })
		time.Sleep(later)
	}
	other.Process.Kill()
	other.Wait()
	if strings.Contains(line, pause.ErrUnavailable.Error()) {
		t.Skip(line)
	} else if line != "now\n" {
		t.Fatalf("the other hotcraft says %q", line)
	}
	return o
}

// goesOn checks that every thread of the program runs, and that its functions
// and its hooks say this in the end.
func (o *orphan) goesOn(value, trace string) {
	o.t.Helper()
	var first, now []string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		o.mu.Lock()
		now = o.last
		o.mu.Unlock()
		if first == nil {
			first = now
		}
		running := 0
		for i := 2; i < 6; i++ {
			if now[i] != first[i] {
				running++
			}
		}
		if running == 4 && (value == "" || now[1] == value && now[6] == trace+"|") {
			return
		}
	}
	o.t.Fatalf("the program doesn't go on as it should: first %v, now %v, want %s %s", first, now, value, trace)
}

// TestKilledPatching kills hotcraft at each moment of a patch. The program goes
// on, all of the patch is there or nothing, and hooks after a patch run if one
// before it did. Another hotcraft knows from the program what happened.
func TestKilledPatching(t *testing.T) {
	t.Parallel()
	dir := buildOrphan(t)
	many := []string{"f0(), f1()", "and 11 more"}
	for _, c := range []struct {
		moment, value, trace string
		patched              []string
	}{
		{"watching", "1", "", nil},
		{"held", "1", "a1,b1:1,c1:1;", nil},
		{"stopped", "1", "a1,b1:1,c1:1;", nil},
		{"written", "2", "a1,b2:0,c2:0;", many},
		{"patched", "2", "a1,b2:0,c2:0;", many},
		{"moving-stopped", "1", "a1,b1:0,c1:0;", []string{"main"}},
		{"moving-written", "2", "a1,b1:0,c1:0;", []string{"main"}},
	} {
		t.Run(c.moment, func(t *testing.T) {
			o := killedAt(t, dir, c.moment, 0)
			o.goesOn(c.value, c.trace)
			target, err := attach.Open(o.pid)
			if err == nil {
				target.Close()
			}
			if runtime.GOARCH != "amd64" {
				if err == nil || !strings.Contains(err.Error(), "doesn't work on this kind of machine yet") {
					t.Errorf("another hcc says %v", err)
				}
				return
			}
			if c.patched == nil && err != nil {
				t.Fatalf("nothing was patched, but another hcc says %v", err)
			}
			for _, name := range c.patched {
				if err == nil || !strings.Contains(err.Error(), name) {
					t.Errorf("another hcc says %v, want %q", err, name)
				}
			}
			o.goesOn(c.value, c.trace)
		})
	}
}

// TestKilledAnywhere kills hotcraft while it patches again and again.
func TestKilledAnywhere(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"ptrace", "signals"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			dir := buildOrphan(t)
			for range 10 {
				o := killedAt(t, dir, how, time.Duration(rand.IntN(50000))*time.Microsecond)
				o.goesOn("", "")
				o.process.Kill()
			}
		})
	}
}

// TestHalfWritten writes jumps while the program runs, which is what happens if
// hotcraft is killed at that moment. No thread may run half a jump.
func TestHalfWritten(t *testing.T) {
	t.Parallel()
	if runtime.GOARCH != "amd64" {
		t.Skip("a jump is one instruction here, which is written at once")
	}
	killedAt(t, buildOrphan(t), "absent", 5*time.Second).goesOn("", "")
}
