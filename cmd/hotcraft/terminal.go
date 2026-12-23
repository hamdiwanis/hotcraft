package main

import (
	"os"
	"syscall"
	"unsafe"
)

// terminal is the terminal's mode when hotcraft started. A program that is
// stopped or crashes may leave it without echo or line editing.
type terminal struct{ mode syscall.Termios }

// openTerminal returns nil if standard input isn't a terminal.
func openTerminal() *terminal {
	t := &terminal{}
	if ioctl(tcGet, unsafe.Pointer(&t.mode)) != 0 {
		return nil
	}
	return t
}

func (t *terminal) restore() {
	// Changing it from the background would stop hotcraft.
	var front int32
	if t != nil && ioctl(syscall.TIOCGPGRP, unsafe.Pointer(&front)) == 0 && int(front) == syscall.Getpgrp() {
		ioctl(tcSet, unsafe.Pointer(&t.mode))
	}
}

func ioctl(request uintptr, p unsafe.Pointer) syscall.Errno {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), request, uintptr(p))
	return e
}
