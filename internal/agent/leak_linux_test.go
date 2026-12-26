package agent

import (
	"testing"
	"time"
)

// starts runs itself again and again, and counts the files that one had which it doesn't know.
const starts = `
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <spawn.h>
#include <sys/wait.h>
#include <unistd.h>
extern char **environ;
volatile unsigned started, leaked;
static void *idle(void *p) { for (;;) pause(); return p; }
static void *start(void *p) {
	char *args[] = {"/proc/self/exe", "again", 0};
	for (pid_t c; !posix_spawn(&c, args[0], 0, 0, args, environ); started++) {
		int how;
		while (waitpid(c, &how, 0) < 0) {}
		if (how) leaked++;
	}
	return p;
}
int main(int argc, char **argv) {
	(void)argv;
	if (argc > 1) {
		for (int i = 3; i < 64; i++) if (fcntl(i, F_GETFD) >= 0) _exit(1);
		_exit(0);
	}
	pthread_t t;
	for (int i = 0; i < 100; i++) pthread_create(&t, 0, idle, 0);
	for (int i = 0; i < 2; i++) pthread_create(&t, 0, start, 0);
	for (;;) pause();
}
`

// A program that is started while the agent looks at the threads doesn't get the files that it reads.
func TestLeakedFiles(t *testing.T) {
	c, at := variables(t, starts, []string{"started", "leaked"})
	read := func(i int) uint32 {
		b, err := c.Read(at[i], 4)
		if err != nil {
			t.Fatal(err)
		}
		return le.Uint32(b)
	}
	for end := time.Now().Add(time.Minute); read(0) < 200; {
		if time.Now().After(end) {
			t.Fatalf("only %d programs started", read(0))
		}
		if _, err := c.request(opStacks, nil); err != nil {
			continue // it found no moment
		}
		if _, err := c.request(opThaw, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := read(1); n > 0 {
		t.Errorf("%d of %d programs got files of the agent", n, read(0))
	}
}
