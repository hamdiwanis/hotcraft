package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const numbers = `
#include <fcntl.h>
#include <stdio.h>
#include <sys/wait.h>
#include <unistd.h>
static void next(const char *who) {
	int a = open("/dev/null", O_RDONLY), b = open("/dev/null", O_RDONLY);
	printf("%s %d %d\n", who, a, b);
	fflush(stdout);
	close(a);
	close(b);
}
int main(void) {
	next("program");
	if (!fork()) {
		next("fork");
		_exit(0);
	}
	wait(0);
	next("program");
	return 0;
}
`

// The program and its forks get the file numbers that they get without hotcraft.
func TestFileNumbers(t *testing.T) {
	_, exe, end := start(t, door(t), numbers, nil)
	is := end()
	alone, err := exec.Command(exe).CombinedOutput()
	if err != nil || is != string(alone) {
		t.Errorf("%q, and alone %q, %v", is, alone, err)
	}
}

const takes = `
#include <dlfcn.h>
#include <fcntl.h>
#include <stdio.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>
static int unknown(int fd) {
	struct sockaddr_un to = {0};
	socklen_t n = sizeof to;
	return fcntl(fd, F_GETFD) >= 0 && (getpeername(fd, (struct sockaddr *)&to, &n) || !to.sun_path[0]);
}
int main(void) {
	while (access(DIR "/go", F_OK)) usleep(1000);
	int null = open("/dev/null", O_RDONLY);
	for (int fd = 3; fd < 2048; fd++)
		if (fd != null && (TAKE)) CLOSE;
	void *h = dlopen(LIBRARY, RTLD_NOW);
	close(open(DIR "/loaded", O_CREAT | O_WRONLY, 0600));
	printf("%s", h ? "loaded" : dlerror());
	return 0;
}
`

// hotcraft has to hear of a library also if the program took the file numbers
// of the agent, except for that of the connection.
func TestHeldLoadsWithoutFiles(t *testing.T) {
	library := "libm.so.6"
	if runtime.GOOS == "darwin" {
		library = "/usr/lib/libz.dylib"
	}
	for name, c := range map[string][2]string{
		"low numbers": {"fd < 64", "dup2(null, fd)"},
		"closed":      {"unknown(fd)", "close(fd)"},
		"replaced":    {"unknown(fd)", "dup2(null, fd)"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a, _, end := start(t, door(t), takes, []string{`-DDIR="` + dir + `"`, "-DTAKE=" + c[0], "-DCLOSE=" + c[1], `-DLIBRARY="` + library + `"`})
			if err := a.HoldLoads(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			select {
			case n := <-a.Loads():
				if _, err := os.Stat(filepath.Join(dir, "loaded")); err == nil {
					t.Error("it didn't wait")
				}
				if err := a.Go(n); err != nil {
					t.Error(err)
				}
			case <-time.After(4 * time.Second):
				t.Error("nobody told hotcraft")
			}
			if out := end(); out != "loaded" {
				t.Errorf("%q", out)
			}
		})
	}
}
