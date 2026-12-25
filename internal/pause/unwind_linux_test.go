package pause

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const library = `
#include <string.h>
void through(void (*f)(int), int n) {
	volatile char big[400];
	memset((char *)big, n, sizeof big);
	f(n);
	big[n] = 1;
}
`

const program = `
#include <signal.h>
#include <stdio.h>
#include <unistd.h>
void through(void (*f)(int), int n);
static void early(int n) { if (n) through(early, n - 1); }
static void handler(int sig) { puts("ready"); fflush(stdout); for (;;) pause(); }
static void inner(int n) { raise(SIGUSR1); }
static void outer(void) { through(inner, 3); }
int main(void) {
	signal(SIGUSR1, handler);
	early(5);
	outer();
}
`

// A thread waits in a signal handler, below a library without frame pointers.
// Other calls have left their return addresses on the stack.
func TestUnwind(t *testing.T) {
	dir := t.TempDir()
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	app := filepath.Join(dir, "app")
	for name, text := range map[string]string{"lib.c": library, "app.c": program} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"-O2", "-fomit-frame-pointer", "-shared", "-fPIC", "-o", "lib.so", "lib.c"},
		{"-O0", "-o", app, "app.c", filepath.Join(dir, "lib.so")},
	} {
		cmd := exec.Command(cc, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	cmd := exec.Command(app)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer Wait(cmd)
	defer cmd.Process.Kill()
	if _, err := io.ReadFull(out, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	p := New(cmd.Process.Pid, 0)
	defer p.Close()
	stacks, err := p.Stacks(nil)
	if errors.Is(err, ErrUnavailable) {
		t.Skip(err)
	}
	if err != nil || len(stacks) != 1 {
		t.Fatalf("%d stacks, %v", len(stacks), err)
	}
	e, err := elf.Open(app)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	syms, _ := e.Symbols()
	var base uint64
	maps, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", cmd.Process.Pid))
	for l := range strings.Lines(string(maps)) {
		if strings.HasSuffix(l, app+"\n") && e.Type == elf.ET_DYN {
			fmt.Sscanf(l, "%x", &base)
			break
		}
	}
	var names []string
	for _, pc := range stacks[0].At {
		for _, s := range syms {
			if at := s.Value + base; elf.ST_TYPE(s.Info) == elf.STT_FUNC && pc > at && pc <= at+s.Size {
				names = append(names, s.Name)
			}
		}
	}
	if got := strings.Join(names, " "); got != "handler inner outer main _start" || stacks[0].Cut {
		t.Errorf("the thread is in %s (cut: %v)", got, stacks[0].Cut)
	}
}
