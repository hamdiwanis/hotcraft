package pause

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const rooms = `#define _GNU_SOURCE
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <sys/resource.h>
#include <unistd.h>
static pthread_barrier_t ready;
static void say(const char *name, long sp, long low) { printf("%s %ld %ld %ld\n", name, sp, (long)__builtin_thread_pointer(), sp - low); }
static void *run(void *name) {
	char here;
	pthread_attr_t a;
	void *low;
	size_t size;
	pthread_getattr_np(pthread_self(), &a);
	pthread_attr_getstack(&a, &low, &size);
	say(name, (long)&here, (long)low);
	pthread_barrier_wait(&ready);
	for (;;) pause();
}
static void start(const char *name, size_t guard, void *stack) {
	pthread_t t;
	pthread_attr_t a;
	pthread_attr_init(&a);
	pthread_attr_setstacksize(&a, 256 << 10);
	pthread_attr_setguardsize(&a, guard);
	if (stack) pthread_attr_setstack(&a, stack, 256 << 10);
	pthread_create(&t, &a, run, (void *)name);
	pthread_barrier_wait(&ready);
}
int main(void) {
	char here;
	struct rlimit r = {4 << 20, 4 << 20};
	setrlimit(RLIMIT_STACK, &r);
	pthread_barrier_init(&ready, 0, 2);
	say("main", (long)&here, (long)&here - (4 << 20));
	start("guarded", 4096, 0);
	start("guarded", 65536, 0);
	start("unguarded", 0, 0);
	start("guarded", 4096, 0);
	start("unguarded", 0, mmap(0, 256 << 10, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0));
	say("other", (long)malloc(1 << 20) + (1 << 19), 0);
	say("other", (long)malloc(100), 0);
	puts("end");
	fflush(stdout);
	for (;;) pause();
}
`

func TestRoom(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "rooms.c"), filepath.Join(dir, "rooms")
	if err := os.WriteFile(src, []byte(rooms), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-pthread", "-o", exe, src).CombinedOutput(); err != nil {
		t.Skipf("%v: %s", err, out)
	}
	cmd := exec.Command(exe)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	if f, err := os.Open(fmt.Sprintf("/proc/%d/mem", cmd.Process.Pid)); err != nil {
		t.Skip(err)
	} else {
		f.Close()
	}
	type thread struct {
		name          string
		sp, own, room uint64
	}
	var all []thread
	var owns []uint64
	for in := bufio.NewScanner(out); in.Scan() && in.Text() != "end"; {
		var th thread
		if _, err := fmt.Sscan(in.Text(), &th.name, &th.sp, &th.own, &th.room); err != nil {
			t.Fatalf("%q: %v", in.Text(), err)
		}
		all, owns = append(all, th), append(owns, th.own)
	}
	if len(all) != 8 {
		t.Fatalf("%d threads: %+v", len(all), all)
	}
	for i, th := range all {
		got := Room(cmd.Process.Pid, th.sp, th.own, owns)
		if th.name == "unguarded" || th.name == "other" {
			if got != 0 {
				t.Errorf("%d: there are %d bytes below %s, but nothing shows it", i, got, th.name)
			}
		} else if got > th.room || got < th.room-128<<10 {
			t.Errorf("%d: %d bytes below %s, want about %d", i, got, th.name, th.room)
		}
	}
}
