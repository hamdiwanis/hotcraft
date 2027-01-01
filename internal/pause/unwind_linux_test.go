package pause

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

const keeper = `
#include <stdint.h>
#include <stdio.h>
void keeps(uintptr_t mine, uintptr_t theirs);
void inner(void);
#if defined(__x86_64__)
__asm__(".globl keeps\n.type keeps, @function\nkeeps:\n.cfi_startproc\n"
	"push %rbp\n.cfi_def_cfa_offset 16\n.cfi_offset 6, -16\nmov %rsp, %rbp\n.cfi_def_cfa_register 6\n"
	"push %rbx\n.cfi_offset 3, -24\nsub $8, %rsp\n"
	"mov %rdi, %rbx\nmov %rsi, %r12\ncall inner\nud2\n.cfi_endproc\n.size keeps, .-keeps\n"
	".globl inner\n.type inner, @function\ninner:\n.cfi_startproc\n"
	"push %rbx\n.cfi_def_cfa_offset 16\n.cfi_offset 3, -16\nxor %ebx, %ebx\n"
	"0: mov $34, %eax\nsyscall\njmp 0b\n.cfi_endproc\n.size inner, .-inner\n");
#else
__asm__(".globl keeps\n.type keeps, %function\nkeeps:\n.cfi_startproc\n"
	"stp x29, x30, [sp, #-32]!\n.cfi_def_cfa_offset 32\n.cfi_offset 29, -32\n.cfi_offset 30, -24\nmov x29, sp\n"
	"str x19, [sp, #16]\n.cfi_offset 19, -16\n"
	"mov x19, x0\nmov x20, x1\nbl inner\nbrk #1\n.cfi_endproc\n.size keeps, .-keeps\n"
	".globl inner\n.type inner, %function\ninner:\n.cfi_startproc\n"
	"str x19, [sp, #-16]!\n.cfi_def_cfa_offset 16\n.cfi_offset 19, -16\nmov x19, #0\n"
	"0: mov x0, #0\nmov x1, #0\nmov x2, #0\nmov x3, #0\nmov x8, #73\nsvc #0\nb 0b\n.cfi_endproc\n.size inner, .-inner\n");
#endif
int main(void) { puts("ready"); fflush(stdout); keeps(0x1234, 0x5678); }
`

// Only what a call has saved a register for can be its own.
func TestKept(t *testing.T) {
	for _, linker := range []string{"bfd", "lld"} {
		t.Run(linker, func(t *testing.T) { kept(t, linker) })
	}
}

// The tables have to lead to where the thread started. Functions of the C library
// can have nothing on the stack (arm64).
func TestKeptAll(t *testing.T) {
	const text = `
#include <signal.h>
#include <stdio.h>
#include <unistd.h>
void waits(void) { for (;;) pause(); }
void hidden(void);
#ifdef __aarch64__
#define CALL "bl"
#else
#define CALL "call"
#endif
__asm__(".text\nhidden: " CALL " waits\nnext: .cfi_startproc\nret\n.cfi_endproc\n");
static void handler(int sig) { waits(); }
int main(int argc, char **argv) {
	printf("%p\n", (void *)waits); fflush(stdout);
	if (argc > 2) hidden();
	if (argc > 1) { signal(SIGUSR1, handler); raise(SIGUSR1); }
	waits();
}
`
	for name, c := range map[string]struct {
		flags, args []string
		found, all  bool
	}{
		"library":  {nil, nil, true, true},
		"signal":   {nil, []string{"signal"}, true, false},
		"gap":      {nil, []string{"into", "hidden"}, true, false},
		"no table": {[]string{"-fno-asynchronous-unwind-tables", "-fno-unwind-tables"}, nil, false, false},
	} {
		t.Run(name, func(t *testing.T) { keptAll(t, text, c.flags, c.args, c.found, c.all) })
	}
}

func keptAll(t *testing.T, text string, flags, args []string, found, all bool) {
	dir := t.TempDir()
	app, source := filepath.Join(dir, "app"), filepath.Join(dir, "app.c")
	if err := os.WriteFile(source, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if out, err := exec.Command(cc, append(slices.Clone(flags), "-o", app, source)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(app, args...)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer Wait(cmd)
	defer cmd.Process.Kill()
	var waits uint64 // the function that calls pause
	if _, err := fmt.Fscanf(out, "0x%x\n", &waits); err != nil {
		t.Fatal(err)
	}
	p := New(cmd.Process.Pid, 0)
	defer p.Close()
	end := time.Now().Add(20 * time.Second)
	for right := 0; right < 5; time.Sleep(10 * time.Millisecond) {
		threads, err := p.Threads()
		if errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		}
		if err != nil || len(threads) != 1 {
			t.Fatalf("%d threads, %v", len(threads), err)
		}
		kept, whole := threads[0].Kept(cmd.Process.Pid, nil)
		is := false
		for to, k := range kept {
			is = is || k.PC > waits && k.PC <= waits+16 && k.FP > 0 && k.SP >= threads[0].SP && k.SP < to
		}
		if is == found && whole == all {
			right++
		} else if whole && !all && is == found || time.Now().After(end) {
			t.Fatalf("the function at %#x isn't among %x (all: %v), from %x", waits, kept, whole, threads[0].Regs)
		}
	}
}

func kept(t *testing.T, linker string) {
	dir := t.TempDir()
	app, source := filepath.Join(dir, "app"), filepath.Join(dir, "app.c")
	if err := os.WriteFile(source, []byte(keeper), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if _, err := exec.LookPath("ld." + linker); err != nil {
		t.Skip(err)
	}
	if out, err := exec.Command(cc, "-fuse-ld="+linker, "-g", "-o", app, source).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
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
	var all []Kept
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		threads, err := p.Threads()
		if errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		}
		if err != nil || len(threads) != 1 {
			t.Fatalf("%d threads, %v", len(threads), err)
		}
		all = nil
		kept, _ := threads[0].Kept(cmd.Process.Pid, nil)
		var calls []uint64
		for to := range kept {
			calls = append(calls, to)
		}
		slices.Sort(calls)
		for _, to := range calls {
			all = append(all, kept[to])
		}
		if len(all) > 1 && slices.Contains(all[1].Values, 0x1234) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no call keeps it: %x", all)
		}
	}
	if len(all[0].Values) != 1 || all[0].Values[0] != 0 || len(all[0].Slots) != 1 {
		t.Errorf("inner: %x", all[0])
	}
	for _, k := range all[:min(3, len(all))] { // up to main
		if slices.Contains(k.Values, 0x5678) {
			t.Errorf("a call keeps a register that it hasn't saved: %x", all)
		}
	}
}

func TestDamagedRecord(t *testing.T) {
	for n, fine := range map[int]bool{2: true, 1 << 17: false} {
		mem := make([]byte, 0x100, 0x100+2*n)
		copy(mem[0x28:], []byte{0x14, 0, 0, 0, 0, 0, 0, 0, 1, 'z', 'R', 0, 1, 0x78, 16, 1, 0x1b, 0x0c, 7, 8, 0x90, 1, 0, 0})
		binary.LittleEndian.PutUint32(mem[0x40:], uint32(13+2*n))
		copy(mem[0x44:], []byte{0x1c, 0, 0, 0, 0x48, 0, 0, 0, 0x20, 0, 0, 0, 0})
		mem = append(append(mem[:0x51], bytes.Repeat([]byte{0x0a}, n)...), bytes.Repeat([]byte{0x0b}, n)...)
		mem = append(mem, make([]byte, 0x100)...)
		u := &unwinder{mem: bytes.NewReader(mem), loaded: []Frame{{From: 0x90, To: 0xb0, Record: 0x40}}}
		f := frame{pc: 0x90, inner: true}
		f.reg[7] = 0x60
		if _, _, err := u.caller(&f); (err == nil) != fine {
			t.Errorf("%d rows put aside: %v", n, err)
		}
	}
}
