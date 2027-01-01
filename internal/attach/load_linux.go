package attach

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const (
	sysPidfdGetfd = 438
	memfdCloexec  = 1
	memfdExec     = 0x10
)

func address() unsafe.Pointer

// loader is what the new thread needs to load the agent. The first part is for
// loader in assembly, the rest is the agent's struct attached.
type loader struct {
	Lib, Name, Format                        uint64
	Dlopen, Dlsym, Dlerror, Dprintf, CloseFD uint64
	Socket, File                             int32
	Mem, Size                                uint64
}

// waits are functions that a thread may wait in for something outside of the
// program. An allocator uses none of them.
var waits = strings.Fields(`poll __poll ppoll select pselect epoll_wait epoll_pwait epoll_pwait2 nanosleep __nanosleep
	clock_nanosleep usleep sleep thrd_sleep pause sigsuspend sigwait sigwaitinfo sigtimedwait accept accept4 connect recv recvfrom
	recvmsg recvmmsg send sendto sendmsg sendmmsg msgrcv msgsnd semop semtimedop wait waitpid wait4 waitid __wait __waitpid __read
	read readv write writev __write ioctl getchar getc fgetc _IO_getc fgets fread getline getdelim __getdelim scanf __isoc99_scanf
	__isoc23_scanf fscanf __isoc99_fscanf __isoc23_fscanf putchar putc fputc _IO_putc fputs puts fwrite printf fprintf vprintf
	vfprintf fflush flock lockf fsync`)

// locks are functions that wait for another thread, which an allocator may do.
var locks = strings.Fields(`pthread_mutex_lock pthread_mutex_timedlock pthread_cond_wait pthread_cond_timedwait
	pthread_cond_clockwait pthread_rwlock_rdlock pthread_rwlock_wrlock pthread_barrier_wait pthread_join pthread_timedjoin_np
	pthread_clockjoin_np sem_wait sem_timedwait sem_clockwait mtx_lock mtx_timedlock cnd_wait cnd_timedwait thrd_join syscall`)

// ready returns nil if a thread is where the program could start another thread
// itself: not inside the C library's or an allocator's code, whose data may be
// half changed, nor in a signal handler that may have interrupted it.
func (p *process) ready(th *pause.Stopped, until time.Time) error {
	calls, err := p.calls(&th.Regs, until)
	if err != nil {
		return err
	}
	own := p.exe.core // it brings its own allocator
	inside := func(i int) bool {
		return i < len(calls) && calls[i].mod.core && calls[i].mod != p.exe
	}
	i := 0
	for inside(i) {
		i++
	}
	if i > 0 {
		fn := calls[i-1].mod.names(calls[i-1].pc)
		has := func(list []string) bool {
			return slices.ContainsFunc(fn, func(n string) bool { return slices.Contains(list, n) })
		}
		if !th.Waits || !has(waits) && !passedOn(th, calls[:i]) && (own || !has(locks) && !handedOn(th)) {
			return fmt.Errorf("it is in %s", append(fn, filepath.Base(calls[i-1].mod.path))[0])
		}
	} else if own {
		return errors.New("the program has its own malloc, and the thread may be in it")
	}
	for i < len(calls) && !inside(i) {
		i++
	}
	// What is left is how the C library started the thread, and the program's
	// first instructions below that.
	n := 0
	for ; inside(i); i++ {
		n++
	}
	if i < len(calls) && calls[i].mod == p.exe && calls[i].pc-p.entry < 64 {
		i, n = i+1, n+1
	}
	if i < len(calls) || n < 2 {
		return errors.New("it was called by the C library")
	}
	return nil
}

// handedOn reports whether a thread waits the way that sem_wait, pthread_join
// and their like do. They may leave the wait to a function without a name. The
// C library's own locks use another kind.
func handedOn(th *pause.Stopped) bool {
	const waitBitset = 9
	return (th.Call == syscall.SYS_FUTEX || th.Call == syscall.SYS_RESTART_SYSCALL) && th.Arg&0x7f == waitBitset
}

// passedOn reports whether the program called one of waits, which went on to what
// makes all system calls and left no trace, as read and recv do on arm64. That takes
// up to three functions, and none has a name.
func passedOn(th *pause.Stopped, calls []call) bool {
	return len(calls) <= 3 && slices.Contains(waitCalls, th.Call) &&
		!slices.ContainsFunc(calls, func(c call) bool { return len(c.mod.names(c.pc)) > 0 })
}

var waitCalls = []uint64{syscall.SYS_PPOLL, syscall.SYS_PSELECT6, syscall.SYS_EPOLL_PWAIT, syscall.SYS_NANOSLEEP, syscall.SYS_CLOCK_NANOSLEEP,
	syscall.SYS_RT_SIGSUSPEND, syscall.SYS_RT_SIGTIMEDWAIT, syscall.SYS_ACCEPT, syscall.SYS_ACCEPT4, syscall.SYS_CONNECT,
	syscall.SYS_RECVFROM, syscall.SYS_RECVMSG, syscall.SYS_SENDTO, syscall.SYS_SENDMSG, syscall.SYS_MSGRCV, syscall.SYS_MSGSND,
	syscall.SYS_SEMOP, syscall.SYS_SEMTIMEDOP, syscall.SYS_WAIT4, syscall.SYS_WAITID, syscall.SYS_READ, syscall.SYS_READV,
	syscall.SYS_WRITE, syscall.SYS_WRITEV, syscall.SYS_IOCTL, syscall.SYS_FLOCK, syscall.SYS_FSYNC}

type call struct {
	pc  uint64
	mod *module
}

// calls returns where a thread is, from the inside out. It gives up at until.
func (p *process) calls(r *syscall.PtraceRegs, until time.Time) (out []call, err error) {
	at := pause.NewRegisters(r)
	for more := true; more; {
		if at.AfterHandler(p.mem) {
			return nil, pause.ErrHandler
		}
		pc := at[len(at)-1]
		m := p.module(pc)
		if m == nil || len(out) > 10000 {
			return nil, pause.ErrLost
		}
		out = append(out, call{pc, m})
		if len(out) > 1 {
			pc-- // a return address may belong to the next function
		}
		if more, err = at.Caller(p.mem, m.unwind, pc, len(out) == 1, until); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Load loads the agent into the program and returns the connection to it. One
// of the program's threads starts another one, which does the rest: loading a
// library takes locks, and the borrowed thread may have to let go of something
// first that the holder of such a lock waits for. If ctx ends, so does the
// search for a thread. A thread that was found is given back first.
func (t *Target) Load(ctx context.Context, lib string) (*agent.Conn, error) {
	code, err := os.ReadFile(lib)
	if err != nil {
		return nil, err
	}
	if err := t.check(); err != nil {
		return nil, err
	}
	p := t.p
	var conn net.Conn
	why, begun := "", time.Now()
	files := t.fd // stands for a thread that has the program's open files
	defer func() {
		if files != t.fd {
			syscall.Close(files)
		}
	}()
	pick := func(threads []pause.Stopped) (int, uint64, error) {
		if err := context.Cause(ctx); err != nil {
			return 0, 0, err
		}
		if t.edited() {
			return 0, 0, edited(p.note())
		}
		if err := p.look(false); err == errNoLibrary && time.Since(begun) < 2*time.Second {
			return 0, 0, pause.ErrBusy // the program is still loading it
		} else if err != nil {
			return 0, 0, err
		}
		why = ""
		until := time.Now().Add(pause.Longest)
		for i, th := range threads {
			err := p.ready(&th, until)
			if errors.Is(err, pause.ErrLong) {
				return 0, 0, err
			}
			if err == nil {
				if err := borrowable(t.PID, th.TID); err != nil {
					return 0, 0, err
				}
				at := p.unused()
				if at == 0 {
					return 0, 0, errors.New("the program has no room for a few more instructions")
				}
				if pause.MainEnded(t.PID) {
					fd, err := pause.ThreadFD(th.TID)
					if err != nil {
						return 0, 0, fmt.Errorf("the program's main thread has ended, and hcc attach needs Linux 6.9 for such a program: %w", err)
					}
					files = fd
				}
				return i, at, nil
			}
			if why == "" {
				why = fmt.Sprintf("thread %d: %v", th.TID, err)
			}
		}
		return 0, 0, pause.ErrBusy
	}
	for {
		if err := p.learn(ctx); err != nil {
			return nil, err
		}
		t.Stopped, err = pause.Borrow(ctx, t.PID, uint64(binary.Size(loader{}))+1024, pick, func(b *pause.Borrowed) error {
			conn, err = p.start(files, b, code)
			return err
		})
		if !errors.Is(err, errUnread) || time.Since(begun) > 10*time.Second {
			break
		}
	}
	switch {
	case errors.Is(err, pause.ErrBusy):
		return nil, fmt.Errorf("found no moment when the program could safely load the agent (%s)", why)
	case errors.Is(err, pause.ErrUnavailable):
		return nil, fmt.Errorf("the program's threads can't be stopped: %w", err)
	}
	if err != nil {
		return nil, err
	}
	c, err := greet(ctx, conn, t.PID)
	if err != nil && strings.HasSuffix(err.Error(), agent.NoRoom) && p.stay > 0 {
		return nil, fmt.Errorf("the memory near the program is full: %d times, hcc attach has left something there that may still be in use. Start the program again", p.stay)
	}
	return c, err
}

// start starts a thread in the program that loads the library.
func (p *process) start(pidfd int, b *pause.Borrowed, lib []byte) (_ net.Conn, err error) {
	l := loader{
		Dlopen:  p.find("dlopen", "__libc_dlopen_mode"),
		Dlsym:   p.find("dlsym", "__libc_dlsym"),
		Dlerror: p.find("dlerror"),
		Dprintf: p.find("dprintf"),
		CloseFD: p.find("close"),
		Mem:     b.Region[0],
		Size:    b.Region[1],
	}
	create, detach := p.find("pthread_create"), p.find("pthread_detach")
	if l.Dlopen*l.Dlsym*l.Dlerror*l.Dprintf*l.CloseFD*create*detach == 0 {
		return nil, errors.New("the program's C library can't load another library: hcc needs glibc 2.34 or newer, or a program that is linked with -pthread and -ldl")
	}

	// The program gets the library and the socket as open files. It needs no
	// right to read hcc's folders, and nobody else can connect.
	name := b.Data + uint64(binary.Size(l))
	var fd uint64
	var fds []uint64
	defer func() {
		for _, fd := range fds {
			b.Syscall(syscall.SYS_CLOSE, fd)
		}
	}()
	aside := func(fd uint64) uint64 { // the program's own files keep their numbers
		for high := uint64(1000); high > 5; high /= 2 { // it may have a lower limit
			if at, err := b.Syscall(syscall.SYS_FCNTL, fd, syscall.F_DUPFD_CLOEXEC, high); err == nil {
				b.Syscall(syscall.SYS_CLOSE, fd)
				return at
			}
		}
		return fd
	}
	begin, idle := p.idle(lib)
	if p.stay = len(p.agents); begin != 0 {
		p.stay--
	} else {
		if err := b.Write(name, []byte(agentName+"\x00")); err != nil {
			return nil, err
		}
		fd, err = b.Syscall(sysMemfdCreate, name, memfdCloexec|memfdExec)
		if errors.Is(err, syscall.EINVAL) {
			fd, err = b.Syscall(sysMemfdCreate, name, memfdCloexec) // before Linux 6.3
		}
		if err != nil {
			return nil, fmt.Errorf("the program can't open the agent: %w", err)
		}
		fd = aside(fd)
		fds = append(fds, fd)
		if err := os.WriteFile(p.proc(fmt.Sprintf("fd/%d", fd)), lib, 0); err != nil {
			return nil, err
		}
	}
	if _, err := b.Syscall(syscall.SYS_SOCKETPAIR, syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0, name); err != nil {
		return nil, fmt.Errorf("the program can't open a socket: %w", err)
	}
	var pair [8]byte
	if err := b.Read(name, pair[:]); err != nil {
		return nil, err
	}
	theirs, ours := uint64(le.Uint32(pair[:])), uint64(le.Uint32(pair[4:]))
	here, _, e := syscall.Syscall(sysPidfdGetfd, uintptr(pidfd), uintptr(ours), 0)
	b.Syscall(syscall.SYS_CLOSE, ours)
	theirs = aside(theirs)
	fds = append(fds, theirs)
	if e != 0 {
		return nil, fmt.Errorf("hcc can't take the program's socket (this needs Linux 5.6): %w", e)
	}
	f := os.NewFile(here, "agent")
	conn, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()

	// Debuggers open the library by this path, so its file stays open in the
	// program. The C library compares it with those of earlier agents, whose
	// file may be closed: hence the dots.
	text := []string{
		p.proc(fmt.Sprintf("%sfd/%d", strings.Repeat("./", len(p.agents)), fd)),
		"hotcraft_attach",
		"%s",
	}
	l.Socket, l.File = int32(theirs), int32(fd)
	at := name
	for i, to := range []*uint64{&l.Lib, &l.Name, &l.Format} {
		*to = at
		at += uint64(len(text[i]) + 1)
	}
	var data bytes.Buffer
	binary.Write(&data, le, l)
	data.WriteString(strings.Join(text, "\x00") + "\x00")
	code := unsafe.Slice((*byte)(address()), 256)
	if err := errors.Join(b.Write(b.Data, data.Bytes()), b.Write(b.Code, code)); err != nil {
		return nil, err
	}
	id, arg := at, b.Data
	if begin != 0 {
		arg += uint64(unsafe.Offsetof(l.Socket))
		if err := b.Write(idle, make([]byte, 4)); err != nil { // another hcc may look before the thread runs
			return nil, err
		}
	} else {
		begin = b.Code
	}
	if rc, err := b.Call(create, id, 0, begin, arg); err != nil {
		return nil, err
	} else if rc != 0 {
		return nil, fmt.Errorf("the program can't start another thread: %w", syscall.Errno(rc))
	}
	fds = nil // the thread closes them
	var thread [8]byte
	if err := b.Read(id, thread[:]); err != nil {
		return nil, err
	}
	_, err = b.Call(detach, le.Uint64(thread[:]))
	return conn, err
}
