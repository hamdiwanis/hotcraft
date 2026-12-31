package watch

import (
	"syscall"
	"testing"
	"unsafe"
)

// mute has w get no events until the function it returns is called: a Mac tells
// of each local save, but not of one that another machine makes.
func mute(t *testing.T, w *Files) func() {
	all := func(how int) {
		w.lock(func() {
			for id := range w.src.open {
				k := []syscall.Kevent_t{{Fflags: syscall.NOTE_WRITE | syscall.NOTE_EXTEND | syscall.NOTE_ATTRIB | syscall.NOTE_LINK | syscall.NOTE_DELETE | syscall.NOTE_RENAME | syscall.NOTE_REVOKE}}
				syscall.SetKevent(&k[0], id, syscall.EVFILT_VNODE, how)
				_, err := syscall.Kevent(w.src.queue, k, nil, nil)
				must(t, err)
			}
		})
	}
	all(syscall.EV_DELETE)
	return func() { all(syscall.EV_ADD | syscall.EV_CLEAR) }
}

// flush sets the file's time, which a Mac otherwise does much later.
func flush(t *testing.T, m []byte) {
	if _, _, err := syscall.Syscall(syscall.SYS_MSYNC, uintptr(unsafe.Pointer(&m[0])), uintptr(len(m)), 0x10); err != 0 {
		t.Fatal(err)
	}
}
