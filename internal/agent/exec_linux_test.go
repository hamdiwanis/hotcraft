package agent

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const execs = `
#include <dlfcn.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>

static long (*real)(long, ...);
static volatile int asked, blocked, sent;

static void until(volatile int *is) {
	while (!*is) usleep(100);
}

long syscall(long n, ...) {
	if (!real) real = (long (*)(long, ...))dlsym(RTLD_NEXT, "syscall");
	long a[6];
	va_list l;
	va_start(l, n);
	for (int i = 0; i < 6; i++) a[i] = va_arg(l, long);
	va_end(l);
	if (n == SYS_rt_tgsigqueueinfo) {
		asked = 1;
		until(&blocked);
	}
	long is = real(n, a[0], a[1], a[2], a[3], a[4], a[5]);
	if (n == SYS_rt_tgsigqueueinfo) sent = 1;
	return is;
}

int main(int argc, char **argv) {
	sigset_t all;
	sigfillset(&all);
	if (argc > 1) {
		sigprocmask(SIG_UNBLOCK, &all, 0);
		return 0;
	}
	if (!fork()) {
		alarm(30);
		until(&asked);
		sigprocmask(SIG_BLOCK, &all, 0);
		blocked = 1;
		until(&sent);
		execl(argv[0], argv[0], "again", (char *)0);
	}
	int status = -1;
	wait(&status);
	printf("%d", status);
	return 0;
}
`

// aFork waits for one of the program.
func aFork(t *testing.T, l *net.UnixListener) *Conn {
	t.Helper()
	u, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	_, h, _, err := ReadKnock(u)
	if err != nil || h == nil {
		t.Fatalf("it isn't a fork: %v", err)
	}
	k := listen(u, false)
	k.Hello = *h
	return k
}

// The signal that stops a fork may come when that goes on with another program.
func TestStopExec(t *testing.T) {
	l := door(t)
	_, _, end := start(t, l, execs, []string{"-rdynamic", "-pthread"})
	aFork(t, l).Threads()
	if status := end(); status != "0" {
		t.Errorf("the fork's next program ended with status %s", status)
	}
}

const reopens = `
#include <dlfcn.h>
#include <fcntl.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>

long syscall(long n, ...) {
	static long (*real)(long, ...);
	if (!real) real = (long (*)(long, ...))dlsym(RTLD_NEXT, "syscall");
	long a[6];
	va_list l;
	va_start(l, n);
	for (int i = 0; i < 6; i++) a[i] = va_arg(l, long);
	va_end(l);
	long is = real(n, a[0], a[1], a[2], a[3], a[4], a[5]);
	if (n == SYS_openat) usleep(300);
	return is;
}

int main(void) {
	if (!fork()) {
		prctl(PR_SET_PDEATHSIG, SIGKILL);
		for (;;) {
			close(0);
			if (open("/dev/null", O_RDONLY) != 0) _exit(2);
		}
	}
	int status = -1;
	wait(&status);
	printf("%d", status);
	return 0;
}
`

// A fork with one thread knows which number its next file gets.
func TestStopFiles(t *testing.T) {
	l := door(t)
	_, _, end := start(t, l, reopens, []string{"-rdynamic", "-pthread"})
	k := aFork(t, l)
	for i := range 100 {
		if _, err := k.Threads(); err != nil {
			t.Fatalf("stop %d: %v; the fork ended with status %s", i, err, end())
		}
	}
}

const grows = `
#include <signal.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <unistd.h>

int main(void) {
	if (!fork()) {
		prctl(PR_SET_PDEATHSIG, SIGKILL);
		if (mmap(0, 100 << 20, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0) == MAP_FAILED) _exit(1);
		sleep(30);
		_exit(0);
	}
	sleep(30);
	return 0;
}
`

// What a fork maps for itself goes right below the libraries.
func TestPoolOfForks(t *testing.T) {
	if runtime.GOARCH == "arm64" {
		t.Skip("a jump doesn't reach farther there")
	}
	l := door(t)
	c, _, _ := start(t, l, grows, []string{"-rdynamic", "-pthread"})
	k := aFork(t, l)
	images, err := c.Images()
	if err != nil {
		t.Fatal(err)
	}
	const size = 32 << 20
	for _, im := range images[1:] {
		at, err := c.NewPool(im.From, im.To, size)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.request(opPool, le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, at), 0), size)); err != nil {
			t.Errorf("%s: %v", im.Path, err)
		}
	}
}

const unfit = `
#include <alloca.h>
#include <fcntl.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <pthread.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>
static char *how;
static void filter(unsigned what) {
	struct sock_filter all[] = {BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_gettid, 0, 1), BPF_STMT(BPF_RET | BPF_K, what),
		BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
	struct sock_fprog prog = {sizeof all / sizeof *all, all};
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) || prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog)) _exit(3);
}
static void *forks(void *p) {
	int alone = !strcmp(how, "little room, no fork");
	if (!alone && fork()) return p;
	if (strstr(how, "little room")) {
		pthread_attr_t a;
		void *low;
		size_t n;
		char here;
		pthread_getattr_np(pthread_self(), &a);
		pthread_attr_getstack(&a, &low, &n);
		*(volatile char *)alloca(&here - (char *)low - 2300) = 1;
	}
	if (!strcmp(how, "a filter")) filter(SECCOMP_RET_KILL_PROCESS);
	close(open(getenv("READY"), O_CREAT | O_WRONLY, 0600));
	poll(0, 0, 2000);
	for (int i = 0; i < 250; i++) poll(0, 0, 10); // one look may find it running
	if (alone && write(1, "0", 1) != 1) _exit(4);
	_exit(0);
}
int main(void) {
	how = getenv("HOW");
	if (!strcmp(how, "a filter from the start")) filter(SECCOMP_RET_ALLOW);
	pthread_attr_t small;
	pthread_attr_init(&small);
	pthread_attr_setstacksize(&small, 64 << 10);
	pthread_t t;
	pthread_create(&t, &small, forks, 0);
	pthread_join(t, 0);
	int status = -1;
	wait(&status);
	printf("%d", status);
	return 0;
}
`

// A signal could end these, so the thread gets none.
func TestStopUnfit(t *testing.T) {
	for how, why := range map[string]string{
		"little room":             "no room for a signal on its stack",
		"little room, no fork":    "no room for a signal on its stack",
		"a filter":                "restricts its own system calls",
		"a filter from the start": "",
	} {
		t.Run(how, func(t *testing.T) {
			l, ready := door(t), filepath.Join(t.TempDir(), "ready")
			k, _, end := start(t, l, unfit, []string{"-pthread"}, "HOW="+how, "READY="+ready, "LD_BIND_NOW=1")
			if !strings.Contains(how, "no fork") {
				k = aFork(t, l)
			}
			for give := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(give) {
					t.Fatal("the fork doesn't begin")
				}
			}
			if why == "" {
				k.filters = pause.Filters(int(k.PID), int(k.PID))
			}
			for range 2 {
				_, err := k.Threads()
				if (err == nil) != (why == "") || err != nil && !strings.Contains(err.Error(), why) {
					t.Errorf("hcc says %v", err)
				}
			}
			if status := end(); status != "0" {
				t.Errorf("the fork ended with status %s", status)
			}
		})
	}
}
