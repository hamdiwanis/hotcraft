package pause

import (
	"bufio"
	"cmp"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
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
#include <unistd.h>
#define NO(n) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, n, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS)
static void *thread(void *arg) {
	struct sock_filter all[] = {BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
		NO(SYS_restart_syscall), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
	struct sock_fprog prog = {sizeof all / sizeof *all, all};
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) || prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog)) return arg;
	printf("%ld\n", syscall(SYS_gettid));
	fflush(stdout);
	for (;;) if (poll(0, 0, 100) == 0) {
		puts("waited");
		fflush(stdout);
	}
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
	_, mine := Filters(os.Getpid(), os.Getpid())
	if _, n := Filters(pid, pid); n != mine {
		t.Errorf("the first thread has %d filters, want %d", n, mine)
	}
	if mode, n := Filters(pid, num(out.Text())); mode != 2 || n != mine+1 {
		t.Errorf("mode %d with %d filters, want 2 with %d", mode, n, mine+1)
	}
}

func num(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
