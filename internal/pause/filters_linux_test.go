package pause

import (
	"bufio"
	"cmp"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// compile starts a program written in C, and returns what it prints.
func compile(t *testing.T, src string, args ...string) (*exec.Cmd, *bufio.Scanner) {
	t.Helper()
	cmd, out, _ := compileWith(t, src, args...)
	return cmd, out
}

// compileWith also returns what the program reads from.
func compileWith(t *testing.T, src string, args ...string) (*exec.Cmd, *bufio.Scanner, io.Writer) {
	t.Helper()
	dir := t.TempDir()
	file, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(file, []byte("#define _GNU_SOURCE\n"+src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-pthread", "-o", exe, file).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		Wait(cmd)
	})
	return cmd, bufio.NewScanner(out), in
}

const filtered = `
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <pthread.h>
#include <stddef.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>
#define NO(n) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, n, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS)
static void *thread(void *arg) {
	struct sock_filter all[] = {BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
		NO(SYS_restart_syscall), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
	struct sock_fprog prog = {sizeof all / sizeof *all, all};
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) || prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog)) return arg;
	printf("%ld\n", syscall(SYS_gettid));
	fflush(stdout);
	struct timespec t = {0, 30000000};
	while (poll(0, 0, 30) == 0 && nanosleep(&t, 0) == 0) {
		puts("waited");
		fflush(stdout);
	}
	return arg;
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, thread, 0);
	pthread_join(t, 0);
}
`

func TestFilters(t *testing.T) {
	cmd, out := compile(t, filtered)
	if !out.Scan() {
		t.Fatal("no thread with a filter")
	}
	pid := cmd.Process.Pid
	mine := Filters(os.Getpid(), os.Getpid())
	if n := Filters(pid, pid); n != mine || Restricted(pid, pid) {
		t.Errorf("the first thread has %d filters, want %d", n, mine)
	}
	tid := num(out.Text())
	if n := Filters(pid, tid); mine < math.MaxInt && n != mine+1 || !Restricted(pid, tid) {
		t.Errorf("the other one has %d filters, want %d", n, mine+1)
	}
}

// TestFiltersTold uses what kernels write: before 5.9 they don't tell the number,
// and before 3.8, or without seccomp, nothing.
func TestFiltersTold(t *testing.T) {
	const name = "Name:\tSeccomp:\t2\nNoNewPrivs:\t1\n"
	old := func(mode string) string {
		return name + "Seccomp:\t" + mode + "\nSpeculation_Store_Bypass:\tvulnerable\n"
	}
	told := func(mode, n string) string { return name + "Seccomp:\t" + mode + "\nSeccomp_filters:\t" + n + "\n" }
	for _, c := range []struct {
		thread, hcc string
		n           int
		restricted  bool
	}{
		{"", "", 0, false},
		{name, name, 0, false},
		{told("0", "0"), told("0", "0"), 0, false},
		{told("2", "1"), told("0", "0"), 1, true},
		{told("2", "1"), told("2", "1"), 1, false},
		{told("2", "2"), told("2", "1"), 2, true},
		{told("0", "0"), told("2", "1"), 0, false},
		{told("1", "0"), told("0", "0"), math.MaxInt, true},
		{old("0"), old("0"), 0, false},
		{old("2"), old("0"), math.MaxInt, true},
		{old("2"), old("2"), math.MaxInt, true}, // one of its own may be among them
		{old("1"), old("0"), math.MaxInt, true},
	} {
		if n := filters(c.thread); n != c.n || beyond(n, filters(c.hcc)) != c.restricted {
			t.Errorf("%q for a thread, %q for hcc: %d filters", c.thread, c.hcc, n)
		}
	}
}

// TestRestricted pauses a thread that would be killed for restart_syscall, with
// which the kernel goes on with some calls.
func TestRestricted(t *testing.T) {
	cmd, out := compile(t, filtered)
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	for i := range 50 {
		if _, err := p.Do(never, func() error { return nil }); err != nil {
			t.Fatalf("pause %d: %v", i, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	for range 5 {
		if !out.Scan() {
			t.Fatal("the program was killed")
		}
	}
}

const sleeps = `
#include <poll.h>
#include <stdio.h>
#include <time.h>
int main(void) {
	struct timespec a, b, t = {0, 250000000};
	puts("");
	fflush(stdout);
	clock_gettime(CLOCK_MONOTONIC, &a);
	poll(0, 0, 250);
	nanosleep(&t, 0);
	clock_gettime(CLOCK_MONOTONIC, &b);
	printf("%d\n", (int)((b.tv_sec - a.tv_sec) * 1000 + (b.tv_nsec - a.tv_nsec) / 1000000));
	return 0;
}
`

// TestTimeLeft pauses a program all the time while it waits. That must not
// begin again each time.
func TestTimeLeft(t *testing.T) {
	cmd, out := compile(t, sleeps)
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !ended(p.pid, p.pid); time.Sleep(10 * time.Millisecond) {
		if _, err := p.Do(never, func() error { return nil }); err != nil {
			break
		}
	}
	if out.Scan(); out.Text() == "" || num(out.Text()) > 1500 {
		t.Errorf("it waited for %s ms, want 500", out.Text())
	}
}

func num(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
