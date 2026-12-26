package agent

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const shares = `
#include <sched.h>
#include <signal.h>
#include <sys/prctl.h>
#include <unistd.h>
static char stack[1 << 16];
static int child(void *p) {
	prctl(PR_SET_PDEATHSIG, SIGKILL);
	while (!p) pause();
	return 0;
}
static void make(int sig) { clone(child, stack + sizeof stack, CLONE_VM | SIGCHLD, sig ? 0 : stack); }
int ready;
int main(void) {
	signal(SIGUSR1, make);
	ready = 1;
	for (;;) pause();
}
`

// late has the program make another process just before its threads are stopped.
type late struct {
	pause.Pauser
	make func()
}

func (p *late) Do(busy func(pc uint64) bool, f func() error) (time.Duration, error) {
	p.make()
	if p.Pauser == nil {
		return 0, pause.ErrUnavailable
	}
	return p.Pauser.Do(busy, f)
}

func TestSharingLate(t *testing.T) {
	for _, way := range []string{"ptrace", "signals"} {
		t.Run(way, func(t *testing.T) {
			c, exe, _ := start(t, door(t), shares, nil)
			im, err := image.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				if b, err := c.Read(im.Globals["ready"].Addr+c.Slide, 1); err != nil || time.Now().After(end) {
					t.Fatal("the program doesn't get ready", err)
				} else if b[0] == 1 {
					break
				}
			}
			if err := c.Write(c.FirstPool, make([]byte, 16), true); err != nil {
				t.Fatal(err)
			}
			pid, other := int(c.PID), 0
			p := &late{make: func() {
				if other == 0 {
					syscall.Kill(pid, syscall.SIGUSR1)
				}
				for end := time.Now().Add(5 * time.Second); other == 0 && time.Now().Before(end); {
					other = pause.Sharing(pid, nil)
				}
			}}
			if way == "ptrace" {
				tid, err := c.Thread()
				if err != nil {
					t.Fatal(err)
				}
				p.Pauser = pause.New(pid, tid)
				defer p.Close()
			}
			code := Code{Jumps: [][2]uint64{{c.FirstPool, c.FirstPool + 8}}}
			var why string
			var with *Sharing
			if _, err := c.Redirect(code, 5, p, &why, nil); !errors.As(err, &with) || with.PID != other || other == 0 {
				t.Fatalf("%v, with process %d", err, other)
			}
			if b, err := c.Read(c.FirstPool, 1); err != nil || b[0] != 0 {
				t.Errorf("the code is % x, %v", b, err)
			}

			syscall.Kill(other, syscall.SIGKILL)
			if _, err := c.Redirect(code, 5, p, &why, nil); err != nil {
				t.Error(err)
			}
			if b, err := c.Read(c.FirstPool, 1); err != nil || b[0] == 0 {
				t.Errorf("the code is % x, %v", b, err)
			}
		})
	}
}
