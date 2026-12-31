package pause

import (
	"io"
	"slices"
	"testing"
	"time"
)

const uring = `
#include <linux/io_uring.h>
#include <pthread.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <unistd.h>
static void *works(void *arg) {
	for (;;) usleep(100);
	return arg;
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, works, 0);
	struct io_uring_params p;
	memset(&p, 0, sizeof p);
	int out[2], ring = (int)syscall(SYS_io_uring_setup, 4, &p);
	if (ring < 0 || pipe(out)) {
		puts("none");
		return 0;
	}
	char *sq = mmap(0, p.sq_off.array + p.sq_entries * 4, PROT_READ | PROT_WRITE, MAP_SHARED, ring, IORING_OFF_SQ_RING);
	char *cq = mmap(0, p.cq_off.cqes + p.cq_entries * sizeof(struct io_uring_cqe), PROT_READ | PROT_WRITE, MAP_SHARED, ring, IORING_OFF_CQ_RING);
	struct io_uring_sqe *s = mmap(0, p.sq_entries * sizeof *s, PROT_READ | PROT_WRITE, MAP_SHARED, ring, IORING_OFF_SQES);
	s->opcode = IORING_OP_SPLICE;
	s->splice_fd_in = 0;
	s->fd = out[1];
	s->len = 100;
	s->splice_off_in = s->off = (__u64)-1;
	((unsigned *)(sq + p.sq_off.array))[0] = 0;
	__atomic_store_n((unsigned *)(sq + p.sq_off.tail), 1, __ATOMIC_RELEASE);
	unsigned *done = (unsigned *)(cq + p.cq_off.tail);
	for (unsigned n = 1; !__atomic_load_n(done, __ATOMIC_ACQUIRE); n = 0) {
		if (n) puts("waits");
		fflush(stdout);
		syscall(SYS_io_uring_enter, ring, n, 1, IORING_ENTER_GETEVENTS, 0, 0);
	}
	printf("%d\n", ((struct io_uring_cqe *)(cq + p.cq_off.cqes))->res);
	return 0;
}
`

// TestIOWorkers pauses a program that the kernel does something for in threads
// of its own.
func TestIOWorkers(t *testing.T) {
	cmd, out, in := compileWith(t, uring)
	if out.Scan(); out.Text() != "waits" {
		t.Skip("no io_uring here")
	}
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	for end := time.Now().Add(patience()); ; time.Sleep(time.Millisecond) {
		tids, _ := p.tids()
		if slices.ContainsFunc(tids, func(tid int) bool { return still(p.pid, tid) }) {
			break
		} else if time.Now().After(end) {
			t.Fatal("the kernel has no thread for it")
		}
	}
	for range 20 {
		if _, err := p.Do(never, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	io.WriteString(in, "hello")
	if out.Scan(); out.Text() != "5" {
		t.Errorf("what the kernel did for the program ended with %s, want 5", out.Text())
	}
}
