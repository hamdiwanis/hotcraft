package watch

import (
	"errors"
	"fmt"
	"syscall"
)

// macOS has kqueue. FSEvents would need no open files, but it calls back into
// the program, which takes cgo, and it only tells after a delay. A folder says
// that something was added, moved or deleted in it, but not what, and nothing
// about writes. So each file has a watch too, and each watch is an open file.

const each = true // needs a file a watch of its own?

var errLimit = errors.New("the limit of open files is reached (ulimit -n, kern.maxfilesperproc)")

const (
	spare   = 256 // open files that hcc may need for something else
	isLocal = 0x1000
)

type source struct {
	queue int
	bell  int // tells that queue has events
	stop  chan struct{}
	open  map[int]bool
	max   int
}

// open calls ring when events wait to be read.
func open(ring func(stop chan struct{})) (*source, error) {
	q, err := syscall.Kqueue()
	if err != nil {
		return nil, fmt.Errorf("the system gives no file events: %w", err)
	}
	bell, err := syscall.Kqueue()
	if err != nil {
		syscall.Close(q)
		return nil, fmt.Errorf("the system gives no file events: %w", err)
	}
	s := &source{queue: q, bell: bell, stop: make(chan struct{}), open: map[int]bool{}, max: 10240}
	go s.wait(ring)
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil {
		s.max = int(n)
	}
	var r syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &r) == nil && r.Cur < uint64(s.max) {
		s.max = int(r.Cur)
	}
	return s, nil
}

func (s *source) wait(ring func(stop chan struct{})) {
	defer syscall.Close(s.bell)
	on := make([]syscall.Kevent_t, 2)
	syscall.SetKevent(&on[0], s.queue, syscall.EVFILT_READ, syscall.EV_ADD|syscall.EV_CLEAR)
	syscall.SetKevent(&on[1], 0, syscall.EVFILT_USER, syscall.EV_ADD)
	var got [1]syscall.Kevent_t
	for {
		n, err := syscall.Kevent(s.bell, on, got[:], nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n == 1 && got[0].Filter == syscall.EVFILT_USER {
			return
		}
		on = nil
		ring(s.stop)
	}
}

func (s *source) close() {
	if s != nil {
		close(s.stop)
		off := []syscall.Kevent_t{{Fflags: syscall.NOTE_TRIGGER}}
		syscall.SetKevent(&off[0], 0, syscall.EVFILT_USER, syscall.EV_ADD)
		syscall.Kevent(s.bell, off, nil, nil)
		for id := range s.open {
			syscall.Close(id)
		}
		syscall.Close(s.queue)
	}
}

func (s *source) add(path string, about uint32) (int, error) {
	if s == nil {
		return 0, syscall.ENOTSUP
	}
	if len(s.open) >= s.max-spare {
		return 0, errLimit
	}
	id, err := syscall.Open(path, syscall.O_EVTONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	for err == syscall.EINTR {
		id, err = syscall.Open(path, syscall.O_EVTONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	}
	if err == syscall.EMFILE || err == syscall.ENFILE {
		return 0, errLimit
	} else if err != nil {
		return 0, err
	}
	k := []syscall.Kevent_t{{Fflags: about | syscall.NOTE_DELETE | syscall.NOTE_RENAME | syscall.NOTE_REVOKE | syscall.NOTE_WRITE}}
	syscall.SetKevent(&k[0], id, syscall.EVFILT_VNODE, syscall.EV_ADD|syscall.EV_CLEAR)
	if _, err := syscall.Kevent(s.queue, k, nil, nil); err != nil {
		syscall.Close(id)
		return 0, err
	}
	s.open[id] = true
	return id, nil
}

func (s *source) folder(path string, _ bool) (int, error) { return s.add(path, 0) }

func (s *source) file(path string) (int, error) {
	return s.add(path, syscall.NOTE_EXTEND|syscall.NOTE_ATTRIB|syscall.NOTE_LINK)
}

func (s *source) forget(id int) {
	delete(s.open, id)
	syscall.Close(id)
}

// read passes on the events that wait. None can be lost here: a watch has one
// place in the queue.
func (s *source) read(f func(event)) (lost bool) {
	if s == nil {
		return false
	}
	some := make([]syscall.Kevent_t, 64)
	for {
		n, err := syscall.Kevent(s.queue, nil, some, &syscall.Timespec{})
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return false
		}
		for _, k := range some[:n] {
			f(event{
				id:   int(k.Ident),
				any:  k.Fflags&syscall.NOTE_WRITE != 0,
				gone: k.Fflags&(syscall.NOTE_DELETE|syscall.NOTE_RENAME|syscall.NOTE_REVOKE) != 0,
			})
		}
		if n < len(some) {
			return false
		}
	}
}

func modified(st *syscall.Stat_t) int64 { return st.Mtimespec.Nano() }

// remote reports whether a folder is on a file system that something else can
// change without an event here, such as another machine.
func remote(path string) bool {
	var st syscall.Statfs_t
	return syscall.Statfs(path, &st) == nil && st.Flags&isLocal == 0
}
