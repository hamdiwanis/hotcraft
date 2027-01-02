package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// swaps closes one library. Before the agent notices, another thread begins to
// load the other one to the same place, and stays in its constructor.
const swaps = `
#include <dlfcn.h>
#include <fcntl.h>
#include <pthread.h>
#include <stdio.h>
#include <sys/mman.h>
#include <unistd.h>

static void *place;
static volatile int closing;
static pthread_t opener;

static int exists(const char *name) { return !access(name, F_OK); }
static void touch(const char *name) { close(open(name, O_CREAT | O_WRONLY, 0600)); }
static void await(const char *name) {
	while (!exists(name)) usleep(1000);
}

static void *open_other(void *p) {
	if (!dlopen("./second.so", RTLD_NOW)) puts(dlerror());
	touch("opened");
	return p;
}

int pthread_mutex_lock(pthread_mutex_t *m) {
	static int (*real)(pthread_mutex_t *);
	if (!real) real = (int (*)(pthread_mutex_t *))dlsym(RTLD_NEXT, "pthread_mutex_lock");
	if (closing && msync(place, 4096, MS_ASYNC)) {
		closing = 0;
		pthread_create(&opener, 0, open_other, 0);
		await("loading");
	}
	return real(m);
}

int main(void) {
	void *first = dlopen("./first.so", RTLD_NOW);
	Dl_info info;
	dladdr(dlsym(first, "number"), &info);
	place = info.dli_fbase;
	touch("ready");
	await("close");
	closing = 1;
	dlclose(first);
	touch("closed");
	pause();
}
`

const swapped = `
#include <fcntl.h>
#include <unistd.h>
int number = 7;
static volatile int waits = WAITS;
__attribute__((constructor)) static void wait(void) {
	if (!waits) return;
	close(open("loading", O_CREAT | O_WRONLY, 0600));
	while (access("go", F_OK)) usleep(1000);
}
`

func TestAnotherLibraryInPlace(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	touch := func(name string) {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	await := func(name string) {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(name); err == nil {
				return
			}
		}
		t.Fatalf("the program isn't %s", name)
	}
	if err := os.WriteFile("lib.c", []byte(swapped), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, waits := range map[string]string{"first.so": "0", "second.so": "1"} {
		if out, err := exec.Command("cc", "-shared", "-fPIC", fmt.Sprintf("-Wl,-z,max-page-size=%d", os.Getpagesize()), "-DWAITS="+waits, "-o", name, "lib.c").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	c, _, _ := start(t, door(t), swaps, []string{"-rdynamic", "-pthread"})
	find := func(name string) Loaded {
		list, err := c.Images()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range list {
			if filepath.Base(l.Path) == name {
				return l
			}
		}
		t.Fatalf("no %s in %v", name, list)
		return Loaded{}
	}
	await("ready")
	first := find("first.so")
	number, err := c.DlsymIn(first.From, "number")
	if err != nil || number == 0 {
		t.Fatal(number, err)
	}
	write := func() error { return c.WriteIn(number, []byte{9, 0, 0, 0}) }
	if err := write(); err != nil {
		t.Fatal(err)
	}

	touch("close")
	await("closed")
	if _, err := c.Images(); err != nil {
		t.Fatal(err)
	}
	if err := write(); !errors.Is(err, ErrClosed) {
		t.Errorf("a write into a library that is being replaced: %v", err)
	}
	touch("go")
	await("opened")
	if err := write(); !errors.Is(err, ErrClosed) {
		t.Errorf("a write into a library that was replaced: %v", err)
	}
	second := find("second.so")
	if second.From != first.From {
		t.Fatalf("this only tests something if the second library is at %#x too, not at %#x", first.From, second.From)
	}
	if second.ID == first.ID {
		t.Error("the second library counts as the first")
	}
	if b, err := c.Read(number, 1); err != nil || b[0] != 7 {
		t.Errorf("the second library has %v, %v", b, err)
	}
	if err := write(); err != nil {
		t.Error(err)
	}
}
