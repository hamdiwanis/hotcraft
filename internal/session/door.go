package session

import (
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// Visit is a start of the program. It waits until Enter or Refuse answers it.
type Visit struct {
	New   bool // the program was built again since it was read
	Came  time.Time
	c     *net.UnixConn
	k     agent.Knock
	pid   int
	proc  *os.Process
	over  chan struct{} // closed when it ends
	in    chan struct{} // closed once forks looks after what it forks
	forks *agent.Forks
}

// Refuse lets the program go on without hotcraft.
func (v *Visit) Refuse() { v.c.Close() }

func (v *Visit) ended() bool {
	select {
	case <-v.over:
		return true
	default:
		return false
	}
}

// door lets the program in, and nothing else that the command starts. If the
// command starts the program again later, it lets that in too. Only what the
// command starts knows the path of the socket.
type door struct {
	l     *net.UnixListener
	path  string        // of the program
	in    chan *Visit   // the last one that nobody has seen yet
	first chan struct{} // closed when one comes
	more  func(pid int) // told about others that run while the last one does

	mu   sync.Mutex
	exe  agent.File
	last *Visit
}

func openDoor(socket, path string, exe agent.File, more func(pid int)) (*door, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	d := &door{l: l, path: path, in: make(chan *Visit, 1), first: make(chan struct{}), more: more, exe: exe}
	go d.watch()
	return d, nil
}

func (d *door) watch() {
	for {
		c, err := d.l.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return
		} else if err != nil {
			time.Sleep(10 * time.Millisecond) // no file descriptor is free
			continue
		}
		if k, fork, pid, err := agent.ReadKnock(c); err == nil && fork != nil {
			go d.fork(c, fork, pid)
		} else if err != nil || !d.open(c, k, pid) {
			c.Close()
		}
	}
}

// fork is for a process that the program made with fork.
func (d *door) fork(c *net.UnixConn, h *agent.Hello, pid int) {
	if v := d.latest(); v != nil && v.k.PID == h.Root {
		select {
		case <-v.in:
			v.forks.Serve(c, h, pid)
			return
		case <-v.over:
		}
	}
	c.Close()
}

// open reports whether a process is the program.
func (d *door) open(c *net.UnixConn, k agent.Knock, pid int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := &Visit{Came: time.Now(), c: c, k: k, pid: pid, in: make(chan struct{})}
	if k.File != d.exe {
		now, err := os.Stat(d.path)
		if v.New = err == nil && k.File == agent.FileOf(now); !v.New {
			return false
		}
	}
	if d.last == nil {
		close(d.first)
	} else if !d.last.ended() && syscall.Kill(d.last.pid, 0) != syscall.ESRCH { // over can be a moment late
		d.more(pid)
		return false
	}
	v.over = end(pid)
	v.proc, _ = os.FindProcess(pid)
	d.last = v
	select {
	case missed := <-d.in:
		missed.Refuse()
	default:
	}
	d.in <- v
	return true
}

func (d *door) latest() *Visit {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// close waits for the program if that goes on after the command has ended,
// and also for one that is about to come if the command ended well.
func (d *door) close(well bool) {
	if well {
		select {
		case <-d.first:
		case <-time.After(time.Second):
		}
	}
	if v := d.latest(); v != nil {
		<-v.over
	}
	d.l.Close()
}

// end returns a channel that is closed when a process ends, which may not be a
// child.
func end(pid int) chan struct{} {
	over := make(chan struct{})
	fd, err := pause.PIDFD(pid)
	go func() {
		defer close(over)
		if err == nil {
			pause.Over(pid, fd)
			return
		}
		for syscall.Kill(pid, 0) != syscall.ESRCH {
			time.Sleep(100 * time.Millisecond)
		}
	}()
	return over
}
