package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const manners = `#include <cstdint>
#include <cstdio>
#include <string>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <unistd.h>
#include <vector>
int scale(int n) { return n * 2; }
int shift(int n) { return n + 1; }
int main(int argc, char **argv) {
  std::string how = argc > 1 ? argv[1] : "";
  uintptr_t page = uintptr_t(shift) & -4096;
  if (how == "writable" && mprotect((void *)page, 8192, PROT_READ | PROT_WRITE | PROT_EXEC)) return 1;
  if (how == "no new code" && prctl(65 /* PR_SET_MDWE */, 1, 0, 0, 0)) return 1;
  rlimit little = {64 << 20, 64 << 20};
  if (how == "little memory" && setrlimit(RLIMIT_AS, &little)) return 1;
  std::vector<char> own(16 << 20);
  for (int n = 1;; n++) {
    if (how == "writable") *(volatile char *)shift = *(volatile char *)shift;
    std::printf("n=%d pid=%d scale=%d shift=%d\n", n, getpid(), scale(1), shift(1));
    std::fflush(stdout);
    usleep(20000);
  }
}
`

func buildManners(t *testing.T) *app {
	t.Helper()
	return buildFiles(t, map[string]string{"main.cpp": manners}, func(string) []string { return []string{"-g", "-O0"} })
}

func startManners(t *testing.T, how string) (*app, state) {
	t.Helper()
	a := buildManners(t)
	a.start("", nil, how)
	return a, a.next()
}

func TestWritableCode(t *testing.T) {
	t.Parallel()
	a, first := startManners(t, "writable")
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.want(a.next(), "scale", "20", "shift", "2", "pid", first["pid"])
	a.patched(a.edit("main.cpp", "n + 1", "n + 2"), "shift(int)")
	a.want(a.next(), "scale", "20", "shift", "3", "pid", first["pid"])
}

func TestLittleMemory(t *testing.T) {
	t.Parallel()
	a, first := startManners(t, "little memory")
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.patched(a.edit("main.cpp", "n + 1", "n + 2"), "shift(int)")
	a.want(a.next(), "scale", "20", "shift", "3", "pid", first["pid"])
}

func TestNoNewCode(t *testing.T) {
	t.Parallel()
	a, first := startManners(t, "no new code")
	for range 2 {
		a.refused(a.edit("main.cpp", "n * 2", "n * 20"), "the program doesn't allow new code in its memory")
		a.want(a.next(), "scale", "2", "pid", first["pid"])
		a.edit("main.cpp", "n * 20", "n * 2")
	}
	a = buildManners(t)
	a.startBuild("no new code")
	a.want(a.restarted(a.next(), "main.cpp", "n * 2", "n * 20"), "scale", "20")
}

const restricted = `#include <cstddef>
#include <cstdio>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <string>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>
int scale(int n) { return n * 2; }
void restrict_calls(int whom) {
  sock_filter few[] = {
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(seccomp_data, nr)),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_write, 3, 0),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_clock_nanosleep, 2, 0),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_exit_group, 1, 0),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
  };
  sock_fprog p = {6, few};
  prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
  if (syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, whom, &p)) _exit(1);
}
int main(int argc, char **argv) {
  std::string how = argc > 1 ? argv[1] : "";
  while (argc > 2 && access(argv[2], F_OK)) usleep(20000);
  int worker = how.find("worker") != how.npos && fork() == 0, pid = getpid();
  if (worker || how == "itself") restrict_calls(how == "one of a worker" ? 0 : SECCOMP_FILTER_FLAG_TSYNC);
  for (int n = 1;; n++) {
    std::string line = "n=" + std::to_string(n) + " worker=" + std::to_string(worker) + " pid=" + std::to_string(pid) + " scale=" + std::to_string(scale(1)) + "\n";
    if (write(1, line.data(), line.size()) < 0) _exit(1);
    usleep(20000);
  }
}
`

func TestRestricted(t *testing.T) {
	t.Parallel()
	const why = "the program restricts its own system calls (seccomp) and could be killed for a patch"
	begin := func(t *testing.T, how string, builds, atOnce bool, env ...string) *app {
		t.Helper()
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": restricted}, func(string) []string { return []string{"-g", "-O0"} })
		a.env = append(a.env, env...)
		now := filepath.Join(a.dir, "now")
		if atOnce {
			now = a.dir
		}
		flags := []string{"-p", a.dir}
		if builds {
			flags = append(flags, "-build", "sh '"+a.dir+"/build.sh'")
		}
		a.launch("", flags, filepath.Join(a.dir, "app"), how, now)
		a.waitLog("watching")
		if !atOnce {
			if err := os.WriteFile(now, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	for name, atOnce := range map[string]bool{"later": false, "at once": true} {
		t.Run(name, func(t *testing.T) {
			a := begin(t, "itself", false, atOnce)
			first := a.next()
			for range 2 {
				a.refused(a.edit("main.cpp", "n * 2", "n * 20"), why)
				a.want(a.next(), "scale", "2", "pid", first["pid"])
				a.edit("main.cpp", "n * 20", "n * 2")
			}
		})
	}
	t.Run("with a build", func(t *testing.T) {
		a := begin(t, "itself", true, false)
		a.want(a.restarted(a.next(), "main.cpp", "n * 2", "n * 20"), "scale", "20")
	})
	fork := func(t *testing.T, how, why string, env ...string) {
		a := begin(t, how, false, false, env...)
		a.next()
		said := a.edit("main.cpp", "n * 2", "n * 20")
		a.patched(said, "scale(int)")
		a.waitLog("still runs its old code")
		a.waitLog(why)
		scale := func(worker string) (last string) {
			for _, l := range a.snapshot(&a.out) {
				if st := parse(l); st["worker"] == worker {
					last = st["scale"]
				}
			}
			return last
		}
		a.next()
		a.poll("the program to run its new code", func() bool { return scale("0") == "20" })
		lines := func() int { return strings.Count(strings.Join(a.snapshot(&a.out), " "), "worker=1") }
		n := lines()
		a.poll("its worker to go on", func() bool { return lines() > n+2 })
		if got := scale("1"); got != "2" {
			t.Errorf("the worker has scale=%s", got)
		}
	}
	t.Run("a fork", func(t *testing.T) { fork(t, "worker", why) })
	t.Run("a fork's thread", func(t *testing.T) {
		fork(t, "one of a worker", "a thread of the program restricts its own system calls (seccomp) and could be killed by a signal", "HOTCRAFT_PAUSE=signals")
	})
}
