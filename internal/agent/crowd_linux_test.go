package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const crowd = `
#include <pthread.h>
#include <stdlib.h>
#include <unistd.h>
volatile int ready;
static void *rest(void *p) { for (;;) pause(); }
int main(void) {
	pthread_attr_t small;
	pthread_attr_init(&small);
	pthread_attr_setstacksize(&small, 64 << 10);
	for (int i = atoi(getenv("CROWD")); i--;) {
		pthread_t t;
		if (pthread_create(&t, &small, rest, 0)) return 1;
	}
	ready = 1;
	rest(0);
}
`

// variables starts a program and returns where some of its variables are.
func variables(t *testing.T, text string, names []string, env ...string) (c *Conn, at []uint64) {
	t.Helper()
	c, exe, _ := start(t, door(t), text, []string{"-pthread"}, env...)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		at = append(at, im.Globals[n].Addr+c.Slide)
	}
	return c, at
}

// Whether hcc stops the threads or the agent does: all of them, or none.
func TestManyThreads(t *testing.T) {
	for _, n := range []int{4000, 4200} {
		c, at := variables(t, crowd, []string{"ready"}, fmt.Sprintf("CROWD=%d", n))
		for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
			if b, err := c.Read(at[0], 4); err != nil || time.Now().After(end) {
				t.Skipf("no %d threads here: %v", n, err)
			} else if b[0] != 0 {
				break
			}
		}
		code := []byte{0, 0, 0, 0}
		if err := c.Write(c.FirstPool, code, true); err != nil {
			t.Fatal(err)
		}
		var why string
		tid, err := c.Thread()
		if err != nil {
			t.Fatal(err)
		}
		for i, p := range []pause.Pauser{nil, pause.New(int(c.PID), tid)} {
			refuses := p == nil && n > 4096
			var stacks []pause.Stack
			if p == nil {
				stacks, err = c.Stacks(nil, nil)
			} else {
				stacks, err = p.Stacks(nil)
			}
			if errors.Is(err, pause.ErrUnavailable) {
				t.Log(err)
				continue
			}
			check := func(err error) {
				t.Helper()
				if (err != nil) != refuses || refuses && !strings.Contains(err.Error(), "more than 4096 threads") {
					t.Errorf("%d threads, by the agent %v: %v", n, p == nil, err)
				}
			}
			if check(err); !refuses && len(stacks) != n+1 {
				t.Errorf("%d of %d threads", len(stacks), n+1)
			}
			begun := time.Now()
			took, err := c.Redirect(Code{Back: [][2]uint64{{c.FirstPool, 4<<56 | uint64(i+1)}}}, 5, p, &why, nil)
			check(err)
			b, rerr := c.Read(c.FirstPool, uint64(len(code)))
			if rerr != nil || (int(b[0]) == i+1) == refuses {
				t.Errorf("%d threads: % x, %v", n, b, rerr)
			}
			t.Logf("%d threads, by the agent %v: stopped for %v of %v", n, p == nil, took, time.Since(begun))
		}
	}
}

// The system may refuse to send a signal.
func TestNoSignalsLeft(t *testing.T) {
	c, _ := variables(t, `
#include <pthread.h>
#include <sys/resource.h>
#include <unistd.h>
static void *rest(void *p) { for (;;) pause(); }
__attribute__((constructor)) static void limit(void) { setrlimit(RLIMIT_SIGPENDING, &(struct rlimit){0, 0}); }
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, rest, 0);
	rest(0);
}
`, nil)
	if stacks, err := c.Stacks(nil, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("%d threads, %v", len(stacks), err)
	}
}

const breeding = `
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <unistd.h>
volatile uint64_t count[8];
static void *run(void *p) {
	uint64_t i = (uintptr_t)p;
	pthread_attr_t detached;
	pthread_attr_init(&detached);
	pthread_attr_setdetachstate(&detached, PTHREAD_CREATE_DETACHED);
	for (int n = 0; n < 2000000; n++) count[i]++;
	pthread_t t;
	while (pthread_create(&t, &detached, run, p)) usleep(100);
	return 0;
}
int main(void) {
	for (uintptr_t i = 0; i < 8; i++) run((void *)i);
	for (;;) pause();
}
`

// Threads that start while the others are being stopped stand still too.
func TestStopsNewThreads(t *testing.T) {
	c, at := variables(t, breeding, []string{"count"})
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", c.PID))
	if err != nil {
		t.Skip(err)
	}
	defer mem.Close()
	counts := func() []byte {
		b := make([]byte, 64)
		if _, err := mem.ReadAt(b, int64(at[0])); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		return b
	}
	var last []byte
	stops := 0
	for i := 0; i < 200 && stops < 50; i++ {
		if _, err := c.request(10, nil); errors.Is(err, ErrRefused) {
			t.Log(err)
			continue // new threads block signals when they begin
		} else if err != nil {
			t.Fatal(err)
		}
		stops++
		was := counts()
		time.Sleep(3 * time.Millisecond)
		if now := counts(); !slices.Equal(was, now) {
			t.Errorf("stop %d missed a thread", i)
		}
		if slices.Equal(was, last) {
			t.Errorf("nothing ran before stop %d", i)
		}
		last = was
		if _, err := c.request(35, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if stops == 0 {
		t.Error("it never stopped")
	}
}

// A fork that doesn't answer may run anything.
func TestSilentFork(t *testing.T) {
	k := &fork{Conn: &Conn{Hello: Hello{PID: uint64(os.Getpid())}}, wake: make(chan struct{}, 1)}
	f := &Forks{all: map[*fork]bool{k: true}}
	for range 2 {
		if got := f.Stacks(nil, nil); len(got) != 1 || !got[0].Lost || !got[0].Silent || !got[0].Fork {
			t.Errorf("%+v", got)
		}
	}
}
