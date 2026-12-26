package agent

import (
	"cmp"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// flushes nearly always has the locks of ThreadSanitizer.
const flushes = `
#include <pthread.h>
#include <sys/mman.h>
#include <unistd.h>
void __tsan_flush_memory(void);
int f(void) { return 1; }
static char room[3 * 65536] __attribute__((aligned(65536)));
int (*volatile at)(void) = f;
char *volatile gone;
volatile long rounds;
static void *flush(void *a) {
	for (;; rounds++) __tsan_flush_memory();
	return a;
}
int main(void) {
	pthread_t t;
	munmap(room + 65536, 65536);
	gone = room + 65536;
	pthread_create(&t, 0, flush, 0);
	sleep(60);
}
`

func TestLocksOfThreadSanitizer(t *testing.T) {
	try := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-fsanitize=thread", "-o", t.TempDir()+"/try", "-x", "c", "-")
	try.Stdin = strings.NewReader("int main(void) { return 0; }")
	if out, err := try.CombinedOutput(); err != nil && os.Getenv("CI") == "" {
		t.Skipf("%s", out)
	}
	for _, test := range []struct{ name, err string }{
		{"patch", ""},
		{"crashes", ""},
		{"other code", "agent: the code changed meanwhile"},
		{"no page", "agent: the program can't get more memory"},
		{"signals", "agent: a thread of the program blocks signals, so it can't be stopped safely"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, exe, _ := start(t, door(t), flushes, []string{"-fsanitize=thread", "-pthread"})
			im, err := image.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			value := func(name string) uint64 {
				b, err := c.Read(im.Globals[name].Addr+c.Slide, 8)
				if err != nil {
					t.Fatal(err)
				}
				return le.Uint64(b)
			}
			for end := time.Now().Add(10 * time.Second); value("rounds") == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("it doesn't begin")
				}
			}
			id, err := c.Thread()
			if err != nil {
				t.Fatal(err)
			}
			p, n := pause.New(int(c.PID), id), 200
			code := Code{Jumps: [][2]uint64{{value("at"), c.FirstPool}}}
			switch test.name {
			case "other code":
				code.Was = [][2]uint64{{value("at"), 1<<56 | 0xcc}}
			case "no page":
				code.Jumps[0][0] = value("gone")
			case "signals":
				p, n = nil, 3
			}
			done, why := make(chan string, 1), ""
			go func() {
				for range n {
					var err error
					if test.name == "crashes" {
						_, err = c.Stop(p, nil, func() error { _, err := c.anyCrashed(); return err })
					} else {
						_, err = c.Redirect(code, 5, p, &why, nil)
					}
					said := ""
					if err != nil {
						said = err.Error()
					}
					if said != test.err {
						done <- "hcc says " + said
						return
					}
				}
				done <- ""
			}()
			select {
			case wrong := <-done:
				if why != "" {
					t.Skip(why)
				}
				if wrong != "" {
					t.Fatal(wrong)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the program stands still")
			}
			was := value("rounds")
			for end := time.Now().Add(10 * time.Second); value("rounds") == was; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the program doesn't go on")
				}
			}
		})
	}
}
