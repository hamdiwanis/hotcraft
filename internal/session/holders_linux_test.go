package session

import (
	"debug/elf"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/link"
)

// The thread's own data has its argument, and the address of its function. That
// is right after a call, as if something returned there.
const watching = `#include <pthread.h>
#include <stdlib.h>
#include <unistd.h>

const long used[40] = {1}, unused[40] = {1};
static __thread const void *volatile kept[2];
int spare(void) { return 1; }

static void stop(void) { abort(); }
static void *watch(void *p) {
	kept[0] = p, kept[1] = (const void *)watch;
	for (;;) {
		usleep(1000);
		if (*(const long *)p == 0) stop();
	}
}
static void halt(void) { abort(); }
static void *leave(void *p) {
	kept[0] = p, kept[1] = (const void *)leave;
	p = 0;
	for (;;) {
		usleep(1000);
		if (p) halt();
	}
}

int main(void) {
	pthread_t a, b;
	pthread_create(&a, 0, watch, (void *)used);
	pthread_create(&b, 0, leave, (void *)unused);
	for (;;) pause();
}
`

func TestThreadArgument(t *testing.T) {
	t.Parallel()
	g := startText(t, watching)
	g.write("main.c", strings.Replace(watching, "return 1", "return 2", 1))
	if _, err := g.Patch(t.Context(), map[string]bool{filepath.Join(g.dir, "main.c"): true}, nil); err != nil {
		t.Fatal(err)
	}
	e, err := elf.Open(filepath.Join(g.dir, "app"))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	symbols, err := e.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	var old []link.Moved
	for _, s := range symbols {
		if s.Name == "used" || s.Name == "unused" {
			at := s.Value + g.Conn.Slide
			old = append(old, link.Moved{Name: s.Name, From: at, To: at + s.Size})
		}
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		uses, err := g.uses(old)
		if err != nil {
			t.Fatal(err)
		}
		watches, stored, wrong := false, false, false
		for _, u := range uses {
			if u.done {
				continue
			}
			watches = watches || u.Func == "watch" && u.What == "used"
			stored = stored || u.Func == "" && !u.runs && u.What == "unused"
			wrong = wrong || u.runs && (u.Func != "watch" || u.What != "used")
		}
		if watches && stored && !wrong {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%+v", uses)
		}
	}
}
