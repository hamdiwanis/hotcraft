package e2e

import (
	"cmp"
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const named = `#include <csignal>
#include <cstddef>
#include <cstdio>
#include <cstring>
#include <link.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <string>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/syscall.h>
#include <unistd.h>
int scale(int n) { return n * 2; }
int shift(int n) { return n + 1; }
volatile sig_atomic_t more;
int count(dl_phdr_info *f, size_t, void *n) {
  if (std::strstr(f->dlpi_name, "scale(int)")) ++*(int *)n;
  return 0;
}
int listed() { int n = 0; dl_iterate_phdr(count, &n); return n; }
long spin(long n) { long r = 0; while (n--) r += n; return r; }
int main(int argc, char **argv) {
  std::string how = argc > 1 ? argv[1] : "";
  if (how == "strict") {
    sock_filter no_files[] = {
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(seccomp_data, nr)),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_openat, 0, 1),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
    };
    sock_fprog p = {4, no_files};
    prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
    if (syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC, &p)) return 1;
  }
  if (how == "few files") {
    int next = dup(0);
    close(next);
    rlimit no_more = {rlim_t(next), rlim_t(next)};
    if (setrlimit(RLIMIT_NOFILE, &no_more)) return 1;
  }
  if (how == "forks") {
    signal(SIGUSR1, [](int) { more = 1; });
    fork();
  }
  for (int n = 1;; n++) {
    if (more) {
      more = 0;
      fork();
    }
    std::printf("n=%d pid=%d scale=%d shift=%d listed=%d spin=%ld\n", n, getpid(), scale(1), shift(1), listed(), spin(1000000) % 7);
    std::fflush(stdout);
    usleep(20000);
  }
}
`

func startNamed(t *testing.T, code, flags string, args ...string) (a *app, pid string) {
	t.Helper()
	a = scratch(t, map[string]string{"main.cpp": code, "try.cpp": "int main() {}\n"})
	with := "CXX -g -O0 -pthread" + flags
	a.library(strings.Fields(strings.Replace(with, "CXX", env("CXX", "c++"), 1)))
	a.made("", with+" -o main.o -c main.cpp", with+" -o app main.o")
	a.env = append(a.env, "HOTCRAFT_POOL=8192") // the second patch needs more memory
	a.start("", nil, args...)
	return a, a.next()["pid"]
}

type mapped struct {
	from, to, off uint64
	perm, path    string
}

func (a *app) mapped(pid, name string) mapped {
	a.t.Helper()
	b, err := os.ReadFile("/proc/" + pid + "/maps")
	if err != nil {
		a.t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		var m mapped
		var dev string
		var inode int
		fmt.Sscanf(l, "%x-%x %s %x %s %d", &m.from, &m.to, &m.perm, &m.off, &dev, &inode)
		if _, path, ok := strings.Cut(l, " /"); ok && filepath.Base(path) == name {
			m.path = "/" + path
			return m
		}
	}
	a.t.Fatalf("no memory of %s:\n%s", name, b)
	return mapped{}
}

func perfMap(pid string) string { return "/tmp/perf-" + pid + ".map" }

func TestNamesForSanitizers(t *testing.T) {
	t.Parallel()
	a, pid := startNamed(t, named, " -fsanitize=undefined")
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.want(a.next(), "scale", "20", "shift", "2", "listed", "1")
	a.patched(a.edit("main.cpp", "n * 20", "n * 30", "n + 1", "n + 2"), "scale(int), shift(int)")
	a.want(a.next(), "scale", "30", "shift", "3", "listed", "2")
	for name, symbols := range map[string][]string{"scale(int)": {"_Z5scalei"}, "scale(int) and 1 more": {"_Z5scalei", "_Z5shifti"}} {
		m := a.mapped(pid, name)
		if m.perm != "r-xp" {
			t.Errorf("%s is %s", name, m.perm)
		}
		f, err := elf.Open(m.path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		have, err := f.Symbols()
		if err != nil || len(have) != len(symbols) {
			t.Errorf("%s has %v: %v", name, have, err)
		}
		for _, s := range symbols {
			found := false
			for _, h := range have {
				found = found || h.Name == s && h.Value >= m.off && h.Value+h.Size <= m.off+m.to-m.from
			}
			if !found {
				t.Errorf("%s has no %s, but %v", name, s, have)
			}
		}
		if s := f.Section(".text"); s == nil || s.Offset != m.off || s.Addr != m.off {
			t.Errorf("%s has %+v at %#x", name, s, m.off)
		}
	}
	if _, err := os.Lstat(perfMap(pid)); err == nil {
		t.Error("perf has a map too")
	}
}

const layout = `#include <cstdio>
#include <hotcraft.h>
#include <pthread.h>
#include <unistd.h>
struct Hero {
  int x = 1;
};
HOTCRAFT_CARRIES(Hero);
static Hero *hero;
static volatile bool stay = true;
static int saved;
HOTCRAFT_BEFORE_PATCH(save) { saved = hero->x; }
HOTCRAFT_AFTER_PATCH(load) { hero = new Hero; hero->x = saved; }
int first() { return 1; }
int slow() { usleep(1000); return hero->x; }
static void *other(void *) { for (;;) slow(); }
void setup() { hero = new Hero; }
int main() {
  setup();
  pthread_t t;
  pthread_create(&t, 0, other, 0);
  for (int n = 1;; n++) {
    hotcraft_frame();
    std::printf("n=%d first=%d\n", n, first());
    std::fflush(stdout);
    usleep(20000);
  }
}
`

const thrower = `#include <atomic>
#include <csignal>
#include <cstdio>
#include <link.h>
#include <sys/time.h>
#include <thread>
#include <unistd.h>
int library(int n);
std::atomic<long> bad, thrown, ticks;
thread_local int depth;
struct Guard { Guard() { depth++; } ~Guard() { depth--; } };
int risky(int n) { if (n % 2) throw n + 1; return 0; }
int through(int n) { Guard g; return risky(n); }
struct List { int n; unsigned long long adds; };
std::atomic<pthread_t> inside;
int count(dl_phdr_info *f, size_t, void *p) {
  List *l = (List *)p;
  pthread_t was = inside.exchange(pthread_self());
  if (was && was != pthread_self()) bad++;
  if (!f->dlpi_name || !f->dlpi_phnum || (l->n++ && l->adds != f->dlpi_adds)) bad++;
  l->adds = f->dlpi_adds;
  inside = was;
  return 0;
}
int modules() {
  static thread_local List last;
  List l = {};
  dl_iterate_phdr(count, &l);
  if (last.n && last.n != l.n && last.adds == l.adds) bad++;
  last = l;
  return l.n;
}
int stop(dl_phdr_info *, size_t, void *) { return 7; }
void tick(int) { modules(); ticks++; }
void check(int (*f)(int), int n) {
  int got = 0;
  try { got = f(n); } catch (int e) { got = e - n; thrown++; }
  if (depth || (n % 2 ? got < 1 || got > 20 : got != 0)) bad++;
}
void work() {
  for (int n = 0;; n++) {
    check(through, n);
    check(library, n);
    if (dl_iterate_phdr(stop, 0) != 7) bad++;
    if (n % 16 == 0) modules(), usleep(2000);
  }
}
void signals(int how) {
  sigset_t s;
  sigemptyset(&s);
  sigaddset(&s, SIGALRM);
  pthread_sigmask(how, &s, 0);
}
void listen() {
  for (signals(SIG_UNBLOCK);;) pause();
}
int main() {
  signal(SIGALRM, tick);
  signals(SIG_BLOCK);
  std::thread(listen).detach();
  for (int i = 0; i < 3; i++) std::thread(work).detach();
  itimerval often = {{0, 5000}, {0, 5000}};
  setitimer(ITIMER_REAL, &often, 0);
  for (int n = 1;; n++) {
    int now = 0, own = 0;
    try { through(1); } catch (int e) { now = e - 1; }
    try { library(1); } catch (int e) { own = e - 1; }
    std::printf("n=%d main=%d library=%d bad=%ld thrown=%ld ticks=%ld modules=%d\n", n, now, own, bad.load(), thrown.load(), ticks.load(), modules());
    std::fflush(stdout);
    usleep(20000);
  }
}
`

// TestExceptionsWhileSaving has threads throw through patched code and list the
// modules, also in a signal handler, while more patches come. Some unwinders need
// the loader's lock and its count of changes for that. The signals have a thread
// of their own: glibc hangs if one comes while its thread takes that lock.
func TestExceptionsWhileSaving(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", "address", "undefined", "thread"} {
		t.Run(cmp.Or(name, "plain"), func(t *testing.T) {
			t.Parallel()
			a := scratch(t, map[string]string{"main.cpp": thrower, "try.cpp": "int main() {}\n",
				"library.cpp": "static int deep(int n) { if (n % 2) throw n + 1; return 0; }\nint library(int n) { return deep(n); }\n"})
			with := "CXX -g -O0 -fPIC -pthread"
			if name != "" {
				with += " -fsanitize=" + name
				a.library(strings.Fields(strings.Replace(with, "CXX", env("CXX", "c++"), 1)))
			}
			a.made("", with+" -o main.o -c main.cpp", with+" -o library.o -c library.cpp", with+" -shared -o liblibrary.so library.o", with+" -o app main.o DIR/liblibrary.so")
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			a.want(first, "main", "1", "library", "1", "bad", "0")
			const edits = 8
			for i := 1; i <= edits; i++ {
				was, is := fmt.Sprintf("throw n + %d;", i), fmt.Sprintf("throw n + %d;", i+1)
				a.patched(a.edit("main.cpp", was, is), "risky(int)")
				a.patched(a.edit("library.cpp", was, is), "deep(int)")
			}
			was, st := a.next(), a.next()
			modules := first.num("modules")
			if name != "" {
				modules += 2 * edits
			}
			a.want(st, "main", itoa(edits+1), "library", itoa(edits+1), "bad", "0", "modules", itoa(modules))
			if st.num("thrown") <= was.num("thrown") || st.num("ticks") <= first.num("ticks") {
				t.Errorf("nothing throws, or no signals come: %v, then %v", was, st)
			}
		})
	}
}

func TestLayoutInFiles(t *testing.T) {
	t.Parallel()
	include, err := filepath.Abs("../include")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := startNamed(t, layout, " -std=c++17 -fsanitize=undefined -I"+include)
	a.patched(a.edit("main.cpp", "return 1; }", "return 2; }"), "first()")
	a.patched(a.edit("main.cpp", "usleep(1000); return", "while (stay) usleep(1000); return"), "slow()")
	a.want(a.next(), "first", "2")
	if a.signals() {
		return // looking at the threads' stacks needs ptrace
	}
	a.refused(a.edit("main.cpp", "int x = 1;", "int y = 2, x = 1;"), "still running: slow()")
}

func TestNamesRefused(t *testing.T) {
	t.Parallel()
	for how, why := range map[string]string{"strict": "seccomp", "few files": "too many open files"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a, pid := startNamed(t, named, " -fsanitize=undefined", how)
			a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
			a.want(a.next(), "scale", "20", "pid", pid)
			a.patched(a.edit("main.cpp", "n + 1", "n + 2"), "shift(int)")
			a.want(a.next(), "scale", "20", "shift", "3", "pid", pid)
			said := strings.Join(a.snapshot(&a.log), "\n")
			if strings.Count(said, "names of patched functions") != 1 || !strings.Contains(strings.ToLower(said), why) {
				t.Errorf("want one line about %q", why)
			}
			if b, _ := os.ReadFile(perfMap(pid)); !strings.Contains(string(b), " scale(int)\n") {
				t.Errorf("perf's map has %q", b)
			}
		})
	}
}

func TestPerfMap(t *testing.T) {
	t.Parallel()
	a, pid := startNamed(t, named, "")
	path := perfMap(pid)
	if _, err := os.Lstat(path); err == nil {
		t.Error("a map before the first patch")
	}
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.patched(a.edit("main.cpp", "n + 1", "helped(n)", "int shift", "static int helped(int n) { return n + 2; } int shift"), "shift(int)", "*")
	a.want(a.next(), "scale", "20", "shift", "3", "listed", "0")
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	b, _ := os.ReadFile(path)
	maps, _ := os.ReadFile("/proc/" + pid + "/maps")
	var names []string
	var from, to uint64
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var at, size uint64
		fmt.Sscanf(l, "%x %x", &at, &size)
		names = append(names, strings.SplitN(l, " ", 3)[2])
		if from, to = min(from, at), max(to, at); from == 0 {
			from = at
		}
		inside := false
		for _, l := range strings.Split(string(maps), "\n") {
			var from, to uint64
			var perm string
			fmt.Sscanf(l, "%x-%x %s", &from, &to, &perm)
			inside = inside || perm == "r-xp" && at >= from && at+size <= to && size > 0 && len(strings.Fields(l)) == 5
		}
		if !inside {
			t.Errorf("%s isn't code that comes from no file", l)
		}
	}
	if to-from < 1<<16 {
		t.Errorf("all of it is in one piece of memory, from %x to %x", from, to)
	}
	for _, n := range []string{"scale(int)", "shift(int)", "helped(int)"} {
		if !slices.Contains(names, n) {
			t.Errorf("the map has no %s, but %q", n, names)
		}
	}
	now := perfMap(a.restartAlong(state{"pid": pid})["pid"])
	a.patched(a.edit("main.cpp", "n * 20", "n * 30"), "scale(int)")
	if b, _ := os.ReadFile(now); strings.Count(string(b), " scale(int)\n") != 2 || !strings.Contains(string(b), " shift(int)\n") {
		t.Errorf("after a restart, the map has %q", b)
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("the first map is still there")
	}
	a.end()
	if _, err := os.Lstat(now); err == nil {
		t.Error("the map is still there")
	}
}

func TestPerfMapOfOthers(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			t.Parallel()
			a, pid := startNamed(t, named, "")
			path, theirs := perfMap(pid), "7f0000000000 10 compiled by a JIT\n"
			t.Cleanup(func() { os.Remove(path) })
			write := func() {
				if err := os.WriteFile(path, []byte(theirs), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if first {
				write()
			}
			a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
			a.next()
			if !first {
				write()
			}
			a.patched(a.edit("main.cpp", "n + 1", "n + 2"), "shift(int)")
			a.want(a.next(), "scale", "20", "shift", "3")
			if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "perf won't know"); n != 1 {
				t.Errorf("%d lines about it", n)
			}
			a.end()
			if b, _ := os.ReadFile(path); string(b) != theirs {
				t.Errorf("the map of others became %q", b)
			}
		})
	}
}

func TestPerfMapLink(t *testing.T) {
	t.Parallel()
	a, pid := startNamed(t, named, "")
	path, mine := perfMap(pid), filepath.Join(a.dir, "mine")
	t.Cleanup(func() { os.Remove(path) })
	if err := os.Symlink(mine, path); err != nil {
		t.Fatal(err)
	}
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.want(a.next(), "scale", "20")
	if _, err := os.Lstat(mine); err == nil {
		t.Error("hcc followed the link")
	}
}

func TestNamesOfForks(t *testing.T) {
	t.Parallel()
	for _, flags := range []string{"", " -fsanitize=undefined"} {
		t.Run(flags, func(t *testing.T) {
			t.Parallel()
			a, _ := startNamed(t, named, flags, "forks")
			a.killForks()
			forked := func(n int) {
				t.Helper()
				a.poll(itoa(n)+" processes", func() bool { return len(a.pids()) == n })
			}
			all := func(pairs ...string) {
				t.Helper()
				for _, pid := range a.pids() {
					a.want(a.of(itoa(pid)), pairs...)
				}
			}
			forked(2)
			a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
			all("scale", "20", "shift", "2")
			syscall.Kill(a.pids()[0], syscall.SIGUSR1)
			forked(3)
			said := a.edit("main.cpp", "n + 1", "n + 2")
			a.patched(said, "shift(int)")
			if !strings.Contains(said, "also in 2 processes it forked") {
				t.Error(said)
			}
			all("scale", "20", "shift", "3")
			for _, pid := range a.pids() {
				b, _ := os.ReadFile(perfMap(itoa(pid)))
				if want := flags == ""; strings.Contains(string(b), " scale(int)\n") != want || strings.Contains(string(b), " shift(int)\n") != want {
					t.Errorf("the map of %d has %q", pid, b)
				}
			}
			a.cmd.Process.Signal(syscall.SIGTERM)
			a.poll("the maps to be gone", func() bool {
				return !slices.ContainsFunc(a.pids(), func(pid int) bool {
					_, err := os.Lstat(perfMap(itoa(pid)))
					return err == nil
				})
			})
		})
	}
}

func TestPerf(t *testing.T) {
	t.Parallel()
	perf, err := exec.LookPath("perf")
	if err != nil {
		t.Skip("there is no perf")
	}
	a, pid := startNamed(t, named, "")
	a.patched(a.edit("main.cpp", "r += n;", "r += n + 1;"), "spin(long)")
	a.next()
	data := filepath.Join(a.dir, "perf.data")
	run := func(args ...string) (string, error) {
		cmd := exec.Command(perf, args...)
		cmd.Env = append(os.Environ(), "HOME="+a.dir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("record", "-e", "cpu-clock", "-o", data, "-p", pid, "--", "sleep", "1"); err != nil {
		t.Skipf("perf can't record here: %v\n%s", err, out)
	}
	if out, err := run("report", "-i", data, "--stdio"); err != nil || !strings.Contains(out, "] spin(long)") {
		t.Errorf("perf report has no spin(long): %v\n%s", err, out)
	}
}
