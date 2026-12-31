package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var lifeFiles = map[string]string{
	"life.c": `#define _GNU_SOURCE
#define _XOPEN_SOURCE 700
#define _DARWIN_C_SOURCE
#include <errno.h>
#include <pthread.h>
#include <setjmp.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/time.h>
#include <ucontext.h>
#include <unistd.h>
#ifdef __APPLE__
int chroot(const char *); // _XOPEN_SOURCE hides it
#endif

int value(void) { return 1; }

static jmp_buf back;
static ucontext_t home, side;
static char stack[256 << 10];
static volatile int in_side, handled, jumps;

void waits(int depth) {
  char room[256];
  memset(room, depth, sizeof room);
  if (depth) waits(depth - 1);
  else swapcontext(&side, &home);
  if (room[17] != depth) _exit(9);
}

static void coroutine(void) {
  for (;;) {
    in_side = value();
    waits(5);
  }
}

void leap(int depth) {
  if (depth) leap(depth - 1);
  usleep(3000);
  jumps++;
  longjmp(back, value());
}

static void soon(void) {
  struct itimerval it = {{0, 0}, {0, 10000}};
  setitimer(ITIMER_REAL, &it, 0);
}

static void on_alarm(int sig) {
  (void)sig;
  int e = errno;
  for (int i = 0; i < 40; i++) usleep(1000);
  handled = value();
  soon();
  errno = e;
}

int main(int argc, char **argv) {
  const char *mode = argc > 1 ? argv[1] : "";
  if (strstr(mode, "fd")) {
    int last = 0;
    for (int fd; (fd = dup(0)) >= 0;) last = fd;
    if (!strcmp(mode, "onefd")) close(last);
  }
  if (!strcmp(mode, "user") && (chroot(".") || setgid(65534) || setuid(65534))) return 3;
  if (!strcmp(mode, "handler")) {
    struct sigaction sa = {.sa_handler = on_alarm, .sa_flags = SA_RESTART};
    sigaction(SIGALRM, &sa, 0);
    soon();
  }
  getcontext(&side);
  side.uc_stack.ss_sp = stack;
  side.uc_stack.ss_size = sizeof stack;
  makecontext(&side, coroutine, 0);
  for (volatile int n = 1;; n++) {
    if (!strcmp(mode, "exec") && access("go", F_OK) == 0) {
      unlink("go");
      execv(argv[0], argv);
    }
    int jumped = 0;
    if (!strcmp(mode, "jumps")) {
      swapcontext(&home, &side);
      jumped = setjmp(back);
      if (!jumped) leap(5);
    }
    printf("n=%d pid=%d value=%d side=%d jumped=%d handled=%d\n", n, (int)getpid(), value(), in_side, jumped, handled);
    fflush(stdout);
    usleep(5000);
  }
}
`,
}

func lives(t *testing.T, mode string, env ...string) *app {
	t.Helper()
	a := buildFiles(t, lifeFiles, func(string) []string { return []string{"-g", "-O0"} })
	a.env, a.cwd = env, a.dir
	a.start("off", nil, mode)
	return a
}

func (a *app) set(what string, was, is int) string {
	a.t.Helper()
	said := a.edit("life.c", fmt.Sprintf("value(void) { return %d; }", was), fmt.Sprintf("value(void) { return %d; }", is))
	a.patched(said, "value")
	a.want(a.next(), what, itoa(is))
	return said
}

func TestLife(t *testing.T) {
	ways := [][]string{nil}
	if runtime.GOOS == "linux" {
		ways = append(ways, []string{"HOTCRAFT_PAUSE=signals"})
	}
	for _, c := range []struct{ mode, what string }{{"nofd", "value"}, {"onefd", "value"}, {"user", "value"}, {"jumps", "side"}, {"handler", "handled"}} {
		if c.mode == "user" && os.Getuid() != 0 {
			continue
		}
		for _, w := range ways {
			t.Run(strings.Join(append(slices.Clone(w), c.mode), " "), func(t *testing.T) {
				t.Parallel()
				a := lives(t, c.mode, w...)
				if len(w) > 0 && (c.mode == "nofd" || c.mode == "onefd" || c.mode == "user") {
					said := a.edit("life.c", "value(void) { return 1; }", "value(void) { return 2; }")
					if !strings.Contains(said, "threads can't be listed") {
						t.Errorf("not refused: %s", said)
					}
					a.want(a.next(), c.what, "1")
					return
				}
				for i := 1; i <= 12; i++ {
					said := a.edit("life.c", fmt.Sprintf("value(void) { return %d; }", i), fmt.Sprintf("value(void) { return %d; }", i+1))
					a.patched(said, "value")
					a.poll(c.what+" to change", func() bool { return a.next()[c.what] == itoa(i+1) })
				}
			})
		}
	}
}

// TestExec has the program replace itself. What was patched is gone then, and
// the addresses mean something else.
func TestExec(t *testing.T) {
	t.Parallel()
	a := lives(t, "exec")
	a.set("value", 1, 2)
	pid := a.next()["pid"]
	if err := os.WriteFile(filepath.Join(a.dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.poll("the new program", func() bool { return a.next()["value"] == "1" })
	if said := a.edit("life.c", "value(void) { return 2; }", "value(void) { return 3; }"); !strings.Contains(said, "exec") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "pid", pid, "value", "1")
}

func TestManyPatches(t *testing.T) {
	t.Parallel()
	a := lives(t, "")
	n := 60
	if s := os.Getenv("HOTCRAFT_MANY"); s != "" {
		fmt.Sscan(s, &n)
	}
	var took []time.Duration
	for i := 1; i <= n; i++ {
		t0 := time.Now()
		said := a.edit("life.c", fmt.Sprintf("value(void) { return %d; }", i), fmt.Sprintf("value(void) { return %d; }", i+1))
		took = append(took, time.Since(t0))
		a.patched(said, "value")
		if i%50 == 0 {
			t.Logf("save %d: %v\n%s", i, took[i-1], said)
		}
	}
	a.want(a.next(), "value", itoa(n+1))
	slices.Sort(took)
	t.Logf("%d saves: median %v, slowest %v", n, took[n/2], took[n-1])
}

const lastThread = `#include <cstdio>
#include <cstdlib>
#include <pthread.h>
#include <sys/wait.h>
#include <unistd.h>
#ifdef HOOKS
#include <hotcraft.h>
HOTCRAFT_AFTER_PATCH(told) {}
#endif
int scale(int n) { return n * 2; }
static pid_t child;
static void *work(void *stop) {
  for (int n = 1; access((char *)stop, F_OK); n++) {
    if (child) std::printf("n=%d scale=%d\n", n, scale(1));
    std::fflush(stdout);
    usleep(20000);
  }
  if (int how = 1; child) {
    bool ended = waitpid(child, &how, 0) == child;
    std::printf("fork=%d how=%d\n", ended, how);
  }
  return 0;
}
int main(int, char **argv) {
  child = fork();
  std::atexit([] { if (child) std::printf("over=1\n"); });
  pthread_t t;
  pthread_create(&t, 0, work, argv[1]);
  pthread_exit(0);
}
`

// TestLastThread has main leave its threads alone. A program ends with the last
// of them, and so do its forks.
func TestLastThread(t *testing.T) {
	t.Parallel()
	for _, hooks := range []string{"-UHOOKS", "-DHOOKS"} {
		t.Run(hooks, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": lastThread}, framesOptions(t, hooks))
			a.start("", nil, filepath.Join(a.dir, "stop"))
			a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
			a.want(a.next(), "scale", "20")
			a.touch("stop")
			a.ends(0)
			out := a.snapshot(&a.out)
			if got := out[len(out)-2:]; !slices.Equal(got, []string{"fork=1 how=0", "over=1"}) {
				t.Errorf("it ends with %q", got)
			}
		})
	}
}
