package main

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

const getPath = 50 // F_GETPATH

// reopen opens the file behind a descriptor for reading.
func reopen(fd int) (name string, f *os.File, err error) {
	var path [1024]byte
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), getPath, uintptr(unsafe.Pointer(&path))); e != 0 {
		return "", nil, e
	}
	name = string(path[:bytes.IndexByte(path[:], 0)])
	f, err = os.Open(name)
	return name, f, err
}
