package e2e

import (
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// It gives up the network for itself and all that it starts, then becomes hcc.
func init() {
	path := os.Getenv("HOTCRAFT_TEST_OFFLINE")
	if path == "" {
		return
	}
	const (
		load  = syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS
		equal = syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K
		give  = syscall.BPF_RET | syscall.BPF_K

		number, firstArgument = 0, 16 // in struct seccomp_data
		kill, allow           = 0x80000000, 0x7fff0000
		noNewPrivileges       = 38
		setSeccomp, filter    = 22, 2
	)
	code := []syscall.SockFilter{
		{Code: load, K: number},
		{Code: equal, Jf: 4, K: syscall.SYS_SOCKET},
		{Code: load, K: firstArgument},
		{Code: equal, Jt: 1, K: syscall.AF_INET},
		{Code: equal, Jf: 1, K: syscall.AF_INET6},
		{Code: give, K: kill},
		{Code: give, K: allow},
	}
	program := syscall.SockFprog{Len: uint16(len(code)), Filter: &code[0]}
	runtime.LockOSThread()
	if _, _, err := syscall.RawSyscall6(syscall.SYS_PRCTL, noNewPrivileges, 1, 0, 0, 0, 0); err != 0 {
		panic(err)
	}
	if _, _, err := syscall.RawSyscall(syscall.SYS_PRCTL, setSeccomp, filter, uintptr(unsafe.Pointer(&program))); err != 0 {
		panic(err)
	}
	if path == "dial" {
		net.Dial("udp", os.Args[1])
		os.Exit(0)
	}
	panic(syscall.Exec(path, append([]string{path}, os.Args[1:]...), os.Environ()))
}

func TestNoNetwork(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"127.0.0.1:9", "[::1]:9"} {
		c := exec.Command(self, address)
		c.Env = append(os.Environ(), "HOTCRAFT_TEST_OFFLINE=dial")
		out, err := c.CombinedOutput()
		if ws, ok := c.ProcessState.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGSYS {
			t.Fatalf("a connection to %s isn't noticed: %v\n%s", address, err, out)
		}
	}

	a := build(t, "app")
	a.bin, a.env = self, []string{"HOTCRAFT_TEST_OFFLINE=" + bin}
	a.configured(settings{"build": "sh build.sh", "on_patch": "true"})
	first := a.next()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.edit("main.cpp", `return "v2";`, `return nothing;`)
	a.edit("main.cpp", `return nothing;`, `return "v2";`)
	now := a.restarted(first, "app.h", "int a, b;", "int a, b, c;")
	a.want(now, "label", "v2")
	pid := itoa(a.cmd.Process.Pid)
	for _, args := range [][]string{{"status", "-pid", pid}, {"restart", "-pid", pid}, {"doctor"}, {"report"}, {"version"}, {"try"}} {
		if out, code := a.in(args...); code != 0 {
			t.Errorf("hcc %s: %d %s", strings.Join(args, " "), code, out)
		}
	}
	a.waitLog("● restarted")
	a.next()
}
