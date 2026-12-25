package main

import (
	"fmt"
	"os"
)

// reopen opens the file behind a descriptor for reading.
func reopen(fd int) (name string, f *os.File, err error) {
	link := fmt.Sprintf("/proc/self/fd/%d", fd)
	if name, err = os.Readlink(link); err != nil {
		return "", nil, err
	}
	f, err = os.Open(link)
	return name, f, err
}
