package session

import (
	"debug/elf"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/link"
)

// The main thread hardly gets any processor time, so it can stay in the other
// context for long. Only from its own can hcc tell that main has the pointer.
const noTurn = `#define _GNU_SOURCE
#include <pthread.h>
#include <sched.h>
#include <sys/resource.h>
#include <sys/syscall.h>
#include <ucontext.h>
#include <unistd.h>

const long used[40] = {1};
static ucontext_t home, away;
static char stack[65536];
static volatile long turns;
int spare(void) { return 1; }
static void work(int n) { while (n--) turns++; }
static void other(void) {
	for (;;) work(300000), swapcontext(&away, &home);
}
static void *busy(void *p) {
	for (;;) work(1000);
}

static void prepare(void) {
	cpu_set_t one;
	CPU_ZERO(&one);
	sched_getaffinity(0, sizeof one, &one);
	int cpu = 0;
	while (!CPU_ISSET(cpu, &one)) cpu++;
	CPU_ZERO(&one);
	CPU_SET(cpu, &one);
	sched_setaffinity(0, sizeof one, &one);
	pthread_t t;
	pthread_create(&t, 0, busy, 0);
	setpriority(PRIO_PROCESS, syscall(SYS_gettid), 15);
	getcontext(&away);
	away.uc_stack.ss_sp = stack, away.uc_stack.ss_size = sizeof stack;
	makecontext(&away, other, 0);
}

int main(void) {
	const long *mine = used;
	prepare();
	for (;;) swapcontext(&home, &away), usleep(*mine * 4000);
}
`

func TestStarved(t *testing.T) {
	g := startText(t, noTurn)
	g.write("main.c", strings.Replace(noTurn, "return 1", "return 2", 1))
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
		if s.Name == "used" {
			at := s.Value + g.Conn.Slide
			old = append(old, link.Moved{Name: s.Name, From: at, To: at + s.Size})
		}
	}
	for range 20 {
		uses, err := g.uses(old)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range uses {
			if u.Func != "main" && !u.done {
				t.Errorf("%+v", u)
			}
		}
	}
}
