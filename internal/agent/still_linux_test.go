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
#include <unistd.h>
void __tsan_flush_memory(void);
int f(void) { return 1; }
int (*volatile at)(void) = f;
static void *flush(void *a) {
	for (;;) __tsan_flush_memory();
	return a;
}
int main(void) {
	pthread_t t;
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
	c, exe, _ := start(t, door(t), flushes, []string{"-fsanitize=thread", "-pthread"})
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Read(im.Globals["at"].Addr+c.Slide, 8)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.Thread()
	if err != nil {
		t.Fatal(err)
	}
	p := pause.New(int(c.PID), id)
	done, why := make(chan error, 1), ""
	go func() {
		var err error
		for i := 0; i < 200 && err == nil; i++ {
			_, err = c.Redirect(Code{Jumps: [][2]uint64{{le.Uint64(b), c.FirstPool}}}, 5, p, &why, nil)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if why != "" {
			t.Skip(why)
		}
		if err != nil {
			t.Error(err)
		}
	case <-time.After(30 * time.Second):
		t.Error("the program stands still")
	}
}
