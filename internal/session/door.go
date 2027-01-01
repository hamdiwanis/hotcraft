package session

import (
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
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
	over  chan struct{} // closed when it ends, or goes on as another program
	gone  func()        // closes over
	in    chan struct{} // closed once forks looks after what it forks
	at    *door
	conn  *agent.Conn
	forks *agent.Forks
	no    atomic.Bool
}

// Refuse lets the program go on without hotcraft.
func (v *Visit) Refuse() {
	v.no.Store(true)
	v.c.Close()
}

func (v *Visit) PID() int { return v.pid }

func (v *Visit) Over() <-chan struct{} { return v.over }

func (v *Visit) known() error {
	if v.pid != int(v.k.PID) {
		return errors.New("the program runs in a PID namespace of its own, so hcc can't look into it")
	}
	return nil
}

// let lets the program go on, and hotcraft talk to it. If wait is true, its own
// code waits for Begun.
func (v *Visit) let(wait bool) error {
	c, err := agent.Welcome(v.c, wait, v.at.pass)
	if err != nil {
		return err
	}
	v.conn, v.forks = c, c.Follow(signals())
	close(v.in)
	go func() {
		<-v.over
		c.End() // a process that the program started may keep the connection open
	}()
	return nil
}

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
	more  chan *Visit   // others that run while the last one does
	shut  chan struct{}
	whole bool // the command isn't over before all of them are
	pass  bool // also let those in that the program itself starts

	mu   sync.Mutex
	exe  agent.File
	last *Visit
	all  []*Visit // that run
}

func openDoor(socket, path string, exe agent.File, whole, pass bool) (*door, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	d := &door{l: l, path: path, in: make(chan *Visit, 1), first: make(chan struct{}), more: make(chan *Visit), shut: make(chan struct{}), whole: whole, pass: pass, exe: exe}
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
	for _, v := range d.running() {
		if v.k.PID != h.Root {
			continue
		}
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
	for _, was := range d.all {
		if was.pid == pid { // it has called exec
			was.gone()
		}
	}
	v := &Visit{Came: time.Now(), c: c, k: k, pid: pid, in: make(chan struct{}), at: d}
	if k.File != d.exe {
		now, err := os.Stat(d.path)
		if v.New = err == nil && k.File == agent.FileOf(now); !v.New {
			return false
		}
	}
	v.over, v.gone = end(pid)
	v.proc, _ = os.FindProcess(pid)
	d.all = append(slices.DeleteFunc(d.all, (*Visit).ended), v)
	if d.last == nil {
		close(d.first)
	} else if !d.last.ended() && syscall.Kill(d.last.pid, 0) != syscall.ESRCH { // over can be a moment late
		go d.another(v)
		return true
	}
	d.last = v
	select {
	case missed := <-d.in:
		missed.Refuse()
	default:
	}
	d.in <- v
	return true
}

// another passes a further instance on if it stays: many run for a moment only.
func (d *door) another(v *Visit) {
	if v.known() != nil || v.let(false) != nil {
		v.Refuse()
	}
	select {
	case <-v.over:
		return
	case <-time.After(stays):
	}
	select {
	case d.more <- v:
	case <-v.over:
	case <-d.shut:
		v.Refuse()
	}
}

// stays is how long an instance runs before it is worth reading the program
// for it.
const stays = time.Second

func (d *door) latest() *Visit {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

func (d *door) running() []*Visit {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.all = slices.DeleteFunc(d.all, (*Visit).ended)
	return slices.Clone(d.all)
}

// met has the instances that hcc edits, or will soon.
func (d *door) met() map[int]bool {
	pids := map[int]bool{}
	if d != nil {
		for _, v := range d.running() {
			pids[v.pid] = !v.no.Load()
		}
	}
	return pids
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
	for rest := d.running(); d.whole && len(rest) > 0; rest = d.running() {
		<-rest[0].over
	}
	d.l.Close()
	close(d.shut)
}

// end returns a channel that is closed when a process ends, which may not be a
// child, or when somebody calls gone.
func end(pid int) (over chan struct{}, gone func()) {
	over = make(chan struct{})
	gone = sync.OnceFunc(func() { close(over) })
	fd, err := pause.PIDFD(pid)
	go func() {
		defer gone()
		if err == nil {
			pause.Over(pid, fd)
			return
		}
		for syscall.Kill(pid, 0) != syscall.ESRCH {
			time.Sleep(100 * time.Millisecond)
		}
	}()
	return over, gone
}
