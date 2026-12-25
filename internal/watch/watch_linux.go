package watch

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// Linux has inotify. One watch covers all files of a folder.

const each = false // needs a file a watch of its own?

var errLimit = errors.New("the system's limit for watching files is reached")

var newQueue, addWatch = syscall.InotifyInit1, syscall.InotifyAddWatch // tests replace them

type source struct {
	fd   int
	in   *os.File
	stop chan struct{}
	buf  [1 << 16]byte
}

// open calls ring when events wait to be read.
func open(ring func(stop chan struct{})) (*source, error) {
	fd, err := newQueue(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, limit(err, "instances")
	}
	s := &source{fd: fd, in: os.NewFile(uintptr(fd), "inotify"), stop: make(chan struct{})}
	c, err := s.in.SyscallConn()
	if err != nil {
		return nil, err
	}
	go c.Read(func(uintptr) bool {
		ring(s.stop)
		return false
	})
	return s, nil
}

func limit(err error, of string) error {
	if err == syscall.ENOSPC || err == syscall.EMFILE {
		return fmt.Errorf("%w (fs.inotify.max_user_%s)", errLimit, of)
	}
	if err != nil && of == "instances" {
		return fmt.Errorf("the system gives no file events: %w", err)
	}
	return err
}

func (s *source) close() {
	if s != nil {
		close(s.stop)
		s.in.Close()
	}
}

func (s *source) add(path string, mask uint32) (int, error) {
	if s == nil {
		return 0, syscall.ENOTSUP
	}
	id, err := addWatch(s.fd, path, mask|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF|syscall.IN_DONT_FOLLOW|syscall.IN_MASK_ADD)
	return id, limit(err, "watches")
}

func (s *source) folder(path string, inside bool) (int, error) {
	mask := uint32(syscall.IN_ONLYDIR | syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_MOVED_FROM | syscall.IN_MOVED_TO)
	if inside {
		mask |= syscall.IN_MODIFY | syscall.IN_ATTRIB
	}
	return s.add(path, mask)
}

func (s *source) file(path string) (int, error) {
	return s.add(path, syscall.IN_MODIFY|syscall.IN_ATTRIB)
}

func (s *source) forget(id int) { syscall.InotifyRmWatch(s.fd, uint32(id)) }

// read passes on the events that wait. It returns true if some were lost.
func (s *source) read(f func(event)) (lost bool) {
	for s != nil {
		n, err := syscall.Read(s.fd, s.buf[:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			break
		}
		more := n > len(s.buf)/2
		for b := s.buf[:n]; len(b) >= syscall.SizeofInotifyEvent; {
			mask := binary.NativeEndian.Uint32(b[4:])
			end := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(b[12:]))
			lost = lost || mask&syscall.IN_Q_OVERFLOW != 0
			f(event{
				id:   int(int32(binary.NativeEndian.Uint32(b))),
				name: strings.TrimRight(string(b[syscall.SizeofInotifyEvent:end]), "\x00"),
				gone: mask&(syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF|syscall.IN_UNMOUNT|syscall.IN_IGNORED) != 0,
			})
			b = b[end:]
		}
		if !more {
			break
		}
	}
	return lost
}

func modified(st *syscall.Stat_t) int64 { return st.Mtim.Nano() }

// remote reports whether a folder is on a file system that something else can
// change without an event here: another machine, or a container's host.
func remote(path string) bool {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return false
	}
	switch uint32(st.Type) {
	case 0x6969, 0x517b, 0xfe534d42, 0xff534d42, // NFS, SMB
		0x65735546, 0x01021997, 0x786f4256, 0xbacbacbc, 0x7c7c6673, // FUSE and virtiofs, 9P, VirtualBox, VMware, Parallels
		0x5346414f, 0x6b414653, 0x73757245, 0x00c36400, // AFS, Coda, Ceph
		0x01161970, 0x7461636f, 0x0bd00bd0: // GFS2, OCFS2, Lustre
		return true
	}
	return false
}
