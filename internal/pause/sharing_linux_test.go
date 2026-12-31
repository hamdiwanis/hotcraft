package pause

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const sharingProgram = `#define _GNU_SOURCE
#include <sched.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/prctl.h>
#include <unistd.h>
static int child(void *none) { (void)none; for (;;) pause(); }
int main(int argc, char **argv) {
	(void)argv;
	char *stack = malloc(1 << 16);
	prctl(PR_SET_PDEATHSIG, SIGKILL);
	printf("%d\n", clone(child, stack + (1 << 16), (argc > 1 ? CLONE_VM : 0) | SIGCHLD, 0));
	fflush(stdout);
	pause();
}
`

func TestSharing(t *testing.T) {
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte(sharingProgram), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, shares := range []bool{true, false} {
		cmd := exec.Command(exe)
		if shares {
			cmd.Args = append(cmd.Args, "shares")
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid, other := cmd.Process.Pid, 0
		if _, err := fmt.Fscan(out, &other); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		want := 0
		if shares {
			want = other
		}
		if got := Sharing(pid, nil); got != want {
			t.Errorf("sharing %v: found %d, not %d", shares, got, want)
		}
		if is, sure := Shares(pid, other); is != shares || !sure {
			t.Errorf("sharing %v: %v, certain: %v", shares, is, sure)
		}
		if is, sure := (process{tid: pid, was: used(pid)}).shares(other); is != shares || sure == shares {
			t.Errorf("without kcmp, sharing %v: %v, certain: %v", shares, is, sure)
		}
		if Sharing(pid, map[int]bool{other: true}) != 0 {
			t.Error("found one that has memory of its own")
		}
		syscall.Kill(other, syscall.SIGKILL)
		cmd.Process.Kill()
		cmd.Wait()
	}
}

func TestLatest(t *testing.T) {
	was := Latest()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if now := Latest(); was == 0 || now == was {
		t.Errorf("%d before and %d after a new process", was, now)
	}
}
