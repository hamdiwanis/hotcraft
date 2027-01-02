//go:build !linux

package pause

import (
	"errors"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// New returns nil: on this system the agent stops threads itself.
func New(pid, except int) Pauser { return nil }

// Wait waits for a program to end. While a debugger is attached, the program is
// the debugger's child, and an ordinary wait fails.
func Wait(cmd *exec.Cmd) error {
	if kq, err := PIDFD(cmd.Process.Pid); err == nil {
		Over(cmd.Process.Pid, kq)
		for t := time.Now(); runtime.GOOS == "darwin" && !ours(cmd.Process.Pid); time.Sleep(10 * time.Millisecond) {
			if time.Since(t) > time.Second {
				return ErrHeld
			}
		}
	}
	return cmd.Wait()
}

func ours(pid int) bool {
	const waitid, byPID, exited, leave = 173, 1, 4, 0x20
	var info [16]uint64
	_, _, e := syscall.Syscall6(waitid, byPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), exited|leave, 0, 0)
	return e != syscall.ECHILD
}

// Ran returns 0: the agent says it with the stacks.
func Ran(pid int, thread uint64) uint64 { return 0 }

// Starved is only for Linux.
func Starved(pid int) func() bool { return func() bool { return false } }

// Room is only for Linux.
func Room(pid int, sp, own uint64, others []uint64) uint64 { return 0 }

// MainEnded is only for Linux.
func MainEnded(pid int) bool { return false }

// Proc is only for Linux.
func Proc(pid int, name string) string { return "" }

// Filters is only for Linux.
func Filters(pid, tid int) int { return 0 }

// Restricted is only for Linux.
func Restricted(pid, tid int) bool { return false }

// Ended reports whether nothing of a process runs any more.
func Ended(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

// Copy is only for Linux.
func Copy(pid int, own [][2]uint64, loaded []Frame, regs []uint64) (func() []Stack, error) {
	return nil, errors.ErrUnsupported
}

// CopyThreads is only for Linux.
func CopyThreads(pid int, regs []uint64) ([]Thread, error) { return nil, errors.ErrUnsupported }

// Kept is only for Linux.
func (t *Thread) Kept(pid int, loaded []Frame) (kept map[uint64]Kept, all bool) { return nil, false }

// PIDFD returns a file that stands for a process. Unlike the number, it never
// means another one later.
func PIDFD(pid int) (int, error) {
	kq, err := syscall.Kqueue()
	if err != nil {
		return -1, err
	}
	syscall.CloseOnExec(kq)
	end := syscall.Kevent_t{Ident: uint64(pid), Filter: syscall.EVFILT_PROC, Flags: syscall.EV_ADD, Fflags: syscall.NOTE_EXIT}
	if _, err := syscall.Kevent(kq, []syscall.Kevent_t{end}, nil, nil); err != nil {
		syscall.Close(kq)
		return -1, err
	}
	return kq, nil
}

// Over waits until a process ends, and closes its PIDFD.
func Over(pid, kq int) error {
	WaitFD(kq)
	return syscall.Close(kq)
}

// WaitFD waits until the process of a PIDFD ends.
func WaitFD(kq int) {
	var ev [1]syscall.Kevent_t
	for {
		if n, err := syscall.Kevent(kq, nil, ev[:], nil); n > 0 || err != nil && err != syscall.EINTR {
			return
		}
	}
}

// Only Linux has other processes that use a program's memory.

func Sharing(pid int, except map[int]bool) int { return 0 }
func Shares(pid, other int) (is, sure bool)    { return false, true }
func Latest() int                              { return 0 }
