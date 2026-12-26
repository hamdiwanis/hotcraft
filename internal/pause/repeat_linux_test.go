package pause

import (
	"io"
	"testing"
	"time"
)

const timeouts = `
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <pthread.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/sendfile.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/uio.h>
#include <sys/un.h>
#include <unistd.h>
static char data[4096];
static struct iovec one = {data, 1};
static int limited(int s) {
	struct timeval t = {1000, 0};
	setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, &t, sizeof t);
	setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &t, sizeof t);
	return s;
}
static int empty(void) {
	int p[2];
	socketpair(AF_UNIX, SOCK_STREAM, 0, p);
	return limited(p[0]);
}
static int full(void) {
	int s = empty();
	while (send(s, data, sizeof data, MSG_DONTWAIT) > 0);
	while (send(s, data, 1, MSG_DONTWAIT) > 0);
	return s;
}
static void back(const char *what, long is) {
	printf("%s: %ld, %s\n", what, is, strerror(is < 0 ? errno : 0));
	fflush(stdout);
}
static void *sends(void *arg) {
	struct mmsghdr m = {.msg_hdr = {.msg_iov = &one, .msg_iovlen = 1}};
	int s = full();
	back("sendmmsg", sendmmsg(s, &m, 1, 0));
	return arg;
}
static void *reads(void *arg) {
	int s = empty();
	back("preadv2", preadv2(s, &one, 1, -1, 0));
	return arg;
}
static void *writes(void *arg) {
	int s = full();
	back("pwritev2", pwritev2(s, &one, 1, -1, 0));
	return arg;
}
static void *splices(void *arg) {
	int p[2], s = empty();
	if (pipe(p)) return arg;
	back("splice", splice(s, 0, p[1], 0, 1, 0));
	return arg;
}
static void *sendsfile(void *arg) {
	int s = full(), f = memfd_create("data", 0);
	if (write(f, data, 1) != 1) return arg;
	off_t at = 0;
	back("sendfile", sendfile(s, f, &at, 1));
	return arg;
}
static struct sockaddr_un here = {AF_UNIX, "socket"};
static struct sockaddr_in there = {.sin_family = AF_INET};
static void *connects(void *arg) {
	int s = limited(socket(AF_UNIX, SOCK_STREAM, 0));
	back("connect to a file", connect(s, (void *)&here, sizeof here));
	return arg;
}
static void *connectsfar(void *arg) {
	int s = limited(socket(AF_INET, SOCK_STREAM, 0));
	back("connect to a port", connect(s, (void *)&there, sizeof there));
	return arg;
}
static int busy(void *at, socklen_t size) {
	struct sockaddr *a = at;
	int l = socket(a->sa_family, SOCK_STREAM, 0);
	if (bind(l, a, size) || listen(l, 0) || getsockname(l, a, &size)) back("listen", -1);
	if (connect(socket(a->sa_family, SOCK_STREAM, 0), a, size)) back("first connect", -1);
	return l;
}
int main(void) {
	pthread_t t;
	there.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	int near = busy(&here, sizeof here), far = busy(&there, sizeof there);
	void *(*all[])(void *) = {sends, reads, writes, splices, sendsfile, connects, connectsfar};
	for (int i = 0; i < 7; i++) pthread_create(&t, 0, all[i], 0);
	usleep(300000);
	puts("ready");
	fflush(stdout);
	getchar();
	puts("paused");
	fflush(stdout);
	accept(near, 0, 0);
	accept(far, 0, 0);
	for (;;) pause();
}
`

// TestRepeat pauses a program while its threads wait in calls that would return
// EINTR then.
func TestRepeat(t *testing.T) {
	cmd, out, in := compileWith(t, timeouts)
	for out.Scan() && out.Text() != "ready" {
		t.Error(out.Text())
	}
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	for range 20 {
		if _, err := p.Do(never, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	io.WriteString(in, "\n")
	for out.Scan() && out.Text() != "paused" {
		t.Error("after a pause: ", out.Text())
	}
	if t.Failed() {
		return
	}
	got := map[string]bool{}
	for range 2 {
		out.Scan()
		got[out.Text()] = true
	}
	for _, want := range []string{"connect to a file: 0, Success", "connect to a port: 0, Success"} {
		if !got[want] {
			t.Errorf("got %v, want %s", got, want)
		}
	}
}
