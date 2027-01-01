package attach

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestGoOn(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	pid := cmd.Process.Pid
	becomes := func(want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); pause.Stopped(pid) != want; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("stopped is %v, want %v", !want, want)
			}
		}
	}
	cmd.Process.Signal(syscall.SIGSTOP)
	becomes(true)
	if _, err := Open(pid); err == nil {
		t.Error("a stopped program isn't refused")
	}
	goOn(pid)
	becomes(false)
}

func TestWake(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // SIGTSTP does nothing in a group without a parent
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	pid := cmd.Process.Pid
	stopped := func(signal syscall.Signal) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); pause.StoppedBy(pid) != signal; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("stopped by %v, want %v", pause.StoppedBy(pid), signal)
			}
		}
	}
	for signal, goesOn := range map[syscall.Signal]bool{syscall.SIGSTOP: true, syscall.SIGTSTP: false} {
		limit := 20 * time.Second
		if !goesOn {
			limit = time.Second
		}
		done := make(chan bool)
		go func() {
			wake(pid, limit)
			close(done)
		}()
		time.Sleep(200 * time.Millisecond)
		cmd.Process.Signal(signal)
		<-done
		if goesOn {
			stopped(0)
			cmd.Process.Signal(signal)
		}
		time.Sleep(100 * time.Millisecond)
		stopped(signal)
		cmd.Process.Signal(syscall.SIGCONT)
		stopped(0)
	}
}

// The agent says why it can't work in the program, and then ends the connection.
func TestRefusal(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := refusal(t.Context(), l, os.Getpid()); err != nil {
		t.Errorf("nobody has said %v", err)
	}
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	const why = "no free memory near the program"
	c.Write(append(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 1), uint32(len(why))), why...))
	c.Close()
	if err := refusal(t.Context(), l, os.Getpid()); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("got %v", err)
	}
}

// A call leaves the program as it was, even if it fails.
func TestCall(t *testing.T) {
	dir := t.TempDir()
	build := func(name, code string, args ...string) string {
		t.Helper()
		src, out := filepath.Join(dir, name+".c"), filepath.Join(dir, name)
		if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command("cc", append(args, "-g", "-o", out, src)...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		return out
	}
	program := build("program", `#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <unistd.h>
unsigned begin;
static void on(int s) {}
static void *waits(void *p) {
	for (;;) usleep(1000);
}
static void *sends(void *to) {
	for (;; usleep(300)) pthread_kill(*(pthread_t *)to, SIGUSR1);
}
int main(int argc, char **argv) {
	if (begin) puts("main runs again");
	begin = *(unsigned *)main;
	signal(SIGUSR1, on);
	pthread_t other, sender;
	pthread_create(&other, 0, waits, 0);
	if (argc == 1) pthread_create(&sender, 0, sends, &other);
	for (long n = 1, sum = 0;; n++) {
		sum += n;
		usleep(1000);
		printf("%ld %d\n", n, sum == n * (n + 1) / 2);
		fflush(stdout);
	}
}
`)
	for name, c := range map[string]struct{ code, want string }{
		"crash": {"int length(const char *s) { int n = 0; while (s[n]) n++; return n; }\nint hotcraft_connect(const char *p) { return length((char *)267); }\n", "EXC_BAD_ACCESS"},
		"hang":  {"#include <unistd.h>\nint hotcraft_connect(const char *p) { for (;;) pause(); }\n", "can't reach hcc"},
		"no breakpoint": {`#include <libkern/OSCacheControl.h>
#include <mach/mach.h>
extern unsigned begin;
int main(int, char **);
int hotcraft_connect(const char *p) { // lldb has one at the start of main
	vm_address_t at = (vm_address_t)main & -vm_page_size;
	if (vm_protect(mach_task_self(), at, vm_page_size, 0, VM_PROT_READ | VM_PROT_WRITE | VM_PROT_COPY)) return 1;
	*(unsigned *)main = begin;
	if (vm_protect(mach_task_self(), at, vm_page_size, 0, VM_PROT_READ | VM_PROT_EXECUTE)) return 1;
	sys_icache_invalidate((void *)main, 4);
	return 0;
}
`, "loaded"},
		"unloaded": {"int missing(void);\nint hotcraft_connect(const char *p) { return missing(); }\n", "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lib := build(name+".dylib", c.code, "-dynamiclib", "-Wl,-undefined,dynamic_lookup", "-Wl,-no_fixup_chains", "-Wl,-bind_at_load")
			cmd := exec.Command(program)
			if name == "hang" { // lldb's time limit begins again with each signal
				cmd.Args = append(cmd.Args, "quiet")
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Wait()
			defer cmd.Process.Kill()
			lines := bufio.NewScanner(out)
			next := func() (n int) {
				t.Helper()
				var right int
				if !lines.Scan() {
					t.Fatal("the program has ended")
				}
				if _, err := fmt.Sscan(lines.Text(), &n, &right); err != nil || right != 1 {
					t.Fatalf("the program printed %q", lines.Text())
				}
				return n
			}
			next()
			said, all, err := (&Target{PID: cmd.Process.Pid}).ask(lib, "/nowhere")
			if err != nil || !strings.Contains(said, c.want) {
				t.Errorf("lldb said %q, %v\n%s", said, err, all)
			}
			for was, end := next(), time.Now().Add(time.Second); time.Now().Before(end); {
				n := next()
				if n != was+1 {
					t.Fatalf("%d comes after %d", n, was)
				}
				was = n
			}
		})
	}
}
