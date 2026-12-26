package pause

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Linux names that package syscall lacks.
const (
	ptraceSeize     = 0x4206
	ptraceInterrupt = 0x4207
	eventStop       = 128 // PTRACE_EVENT_STOP

	pPID      = 1
	wExited   = 4
	wStopped  = 2
	wNoWait   = 0x1000000
	wAll      = 0x40000000
	cldExited = 1
	cldDumped = 3

	sysPidfdOpen = 434
	pollIn       = 1
)

type tracer struct {
	pid, except int
	main        int // hotcraft's own main thread
	calls       chan func()
	// late are threads that didn't stop in time, or ended while stopped.
	// They still have to be let go, or collected.
	late   []*thread
	now    []*thread // stopped at the moment
	child  bool
	loaded []Frame
}

type thread struct {
	tid     int
	stopped bool
	gone    bool
	signal  int // to deliver when it goes on
	repeat
}

// atCall is the signal a thread seems to have stopped with when it is about to
// make a system call.
const atCall = int(syscall.SIGTRAP) | 0x80

// New returns a Pauser for a process. It leaves the thread except alone. If the
// process is a child, it must be waited for with Wait.
func New(pid, except int) Pauser {
	if fd, err := PIDFD(pid); err != nil {
		return nil // Wait couldn't keep its hands off the threads' stops
	} else {
		syscall.Close(fd)
	}
	return newTracer(pid, except)
}

func newTracer(pid, except int) *tracer {
	t := &tracer{pid: pid, except: except, main: os.Getpid(), calls: make(chan func()), child: parent(pid) == os.Getpid()}
	go t.run(0)
	return t
}

// run makes all ptrace calls: only the thread that attached may make them. It
// starts when the thread before has ended, which this one does when it returns.
func (t *tracer) run(before int) {
	runtime.LockOSThread()
	me := syscall.Gettid()
	if me == t.main {
		go t.run(before) // this one can't end
		return
	}
	for syscall.Tgkill(t.main, before, 0) == nil {
		time.Sleep(50 * time.Microsecond)
	}
	for {
		var tick <-chan time.Time
		if len(t.late) > 0 {
			tick = time.After(5 * time.Millisecond)
		}
		select {
		case f, ok := <-t.calls:
			if !ok {
				return // ending this thread detaches whatever is left
			}
			f()
		case <-tick:
			t.settle()
		}
		if len(t.late) > 0 && !slices.ContainsFunc(t.late, func(th *thread) bool { return !th.inside() }) {
			// Ending is the only way to let go of a thread without waking it.
			t.late = nil
			go t.run(me)
			return
		}
	}
}

func (t *tracer) Close() { close(t.calls) }

func (t *tracer) Do(busy func(pc uint64) bool, f func() error) (d time.Duration, err error) {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		done := make(chan struct{})
		t.calls <- func() {
			defer close(done)
			d, err = t.do(busy, f)
		}
		<-done
		if !errors.Is(err, errAgain) {
			return d, err
		}
	}
	return 0, err
}

func (t *tracer) do(busy func(pc uint64) bool, f func() error) (time.Duration, error) {
	if t.settle(); len(t.late) > 0 {
		return 0, fmt.Errorf("%w: a thread of the program doesn't stop: it waits in the kernel", errAgain)
	}
	start := time.Now()
	threads, err := t.stop()
	if err == nil {
		err = t.check(threads, busy)
	}
	if err == nil {
		t.now = threads
		err = f()
		t.now = nil
	}
	t.resume(threads)
	d := time.Since(start)
	t.repeat()
	return d, err
}

var errAgain = errors.New("try again")

// stop stops every thread, including those that start meanwhile. It returns
// the ones it attached to, also when it fails.
func (t *tracer) stop() ([]*thread, error) {
	var all []*thread
	seen := map[int]bool{t.except: true}
	deadline := time.Now().Add(time.Second)
	for {
		tids, err := t.tids()
		if err != nil {
			return all, err
		}
		var fresh []*thread
		for _, tid := range tids {
			if seen[tid] {
				continue
			}
			if e := ptrace(ptraceSeize, tid, syscall.PTRACE_O_TRACESYSGOOD); e != 0 {
				if e == syscall.ESRCH || ended(t.pid, tid) {
					continue // it ended just now; not seen, as the number may come back
				}
				return all, fmt.Errorf("%w: %v", ErrUnavailable, e)
			}
			seen[tid] = true
			th := &thread{tid: tid}
			th.look(t.pid, tid)
			ptrace(ptraceInterrupt, tid, 0)
			all = append(all, th)
			fresh = append(fresh, th)
		}
		if len(fresh) == 0 {
			return all, nil
		}
		for _, th := range fresh {
			for n := 0; !th.stopped && !th.gone; n++ {
				if err := t.poll(th); err != nil {
					return all, err
				}
				if th.stopped || th.gone {
					break
				}
				if n%100 == 99 && th.tid == t.pid && ended(t.pid, th.tid) {
					th.gone = true
					break
				}
				if time.Now().After(deadline) {
					return all, fmt.Errorf("%w: a thread of the program doesn't stop", errAgain)
				}
				if n < 100 {
					runtime.Gosched()
				} else {
					time.Sleep(20 * time.Microsecond)
				}
			}
		}
	}
}

var errEnded = errors.New("the program ended")

// poll looks whether a thread has stopped or ended.
func (t *tracer) poll(th *thread) error {
	ws, err := t.report(th)
	if err != nil || !ws.Stopped() {
		return err
	}
	th.stopped = true
	if uint32(ws)>>16 != eventStop {
		// It stopped because a signal arrived first. That one is handed
		// on when the thread is let go.
		th.signal = int(ws.StopSignal())
	}
	repeatable(th.tid)
	return nil
}

const nothing = syscall.WaitStatus(0xffff) // neither stopped nor ended

// report takes what the kernel has to say about a thread.
func (t *tracer) report(th *thread) (syscall.WaitStatus, error) {
	// Look before taking: if this is the whole program ending, its exit
	// status is for Wait.
	var info [128]byte
	_, _, e := syscall.RawSyscall6(syscall.SYS_WAITID, pPID, uintptr(th.tid), uintptr(unsafe.Pointer(&info)),
		wExited|wStopped|wNoWait|wAll|syscall.WNOHANG, 0, 0)
	if e == syscall.EINTR {
		return nothing, nil
	}
	if e != 0 {
		th.gone = true
		return nothing, nil
	}
	if *(*int32)(unsafe.Pointer(&info[0])) == 0 {
		return nothing, nil // nothing yet
	}
	var ws syscall.WaitStatus
	if code := *(*int32)(unsafe.Pointer(&info[8])); code >= cldExited && code <= cldDumped && th.tid == t.pid {
		th.gone = true
		if !t.child {
			syscall.Wait4(th.tid, &ws, wAll|syscall.WNOHANG, nil) // its parent hears of it only now
		}
		return nothing, errEnded
	}
	if n, err := syscall.Wait4(th.tid, &ws, wAll|syscall.WNOHANG, nil); err != nil || n == 0 {
		return nothing, nil
	}
	th.gone = ws.Exited() || ws.Signaled()
	return ws, nil
}

// check looks at where each thread is.
func (t *tracer) check(threads []*thread, busy func(pc uint64) bool) error {
	for _, th := range threads {
		if th.gone {
			continue
		}
		var r syscall.PtraceRegs
		if err := syscall.PtraceGetRegs(th.tid, &r); err != nil {
			if err == syscall.ESRCH {
				continue // killed while it was stopped
			}
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		if !native(&r) {
			return fmt.Errorf("%w: registers can't be read (emulated CPU?)", ErrUnavailable)
		}
		if busy(r.PC()) {
			return fmt.Errorf("%w: a thread stayed at the start of a function being replaced", errAgain)
		}
	}
	return nil
}

// resume lets the threads go on as if nothing had happened.
func (t *tracer) resume(threads []*thread) {
	for _, th := range threads {
		if th.gone {
			continue
		}
		if !th.stopped || !t.release(th) {
			t.late = append(t.late, th)
		}
	}
}

// repeat sees threads off that make their system call again.
func (t *tracer) repeat() {
	for n := 0; n < 1000 && slices.ContainsFunc(t.late, func(th *thread) bool { return th.underway() }); n++ {
		if n < 100 {
			runtime.Gosched()
		} else {
			time.Sleep(20 * time.Microsecond)
		}
		t.settle()
	}
}

func (t *tracer) release(th *thread) bool {
	if t.restart(th) {
		th.stopped = false
		return false
	}
	if e := ptrace(syscall.PTRACE_DETACH, th.tid, uintptr(th.signal)); e != 0 {
		th.stopped = false // killed: poll will see it end
		return false
	}
	return true
}

// settle lets go of threads that stop only now, and collects ended ones: the
// program can't end before they are collected.
func (t *tracer) settle() {
	var left []*thread
	for _, th := range t.late {
		if !th.stopped {
			t.poll(th)
			th.gone = th.gone || !th.stopped && th.tid == t.pid && ended(t.pid, th.tid)
		}
		if th.gone || th.stopped && t.release(th) {
			continue
		}
		left = append(left, th)
	}
	t.late = left
}

func (t *tracer) tids() ([]int, error) {
	d, err := os.Open(fmt.Sprintf("/proc/%d/task", t.pid))
	if err != nil {
		return nil, errEnded
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	if len(names) == 0 {
		return nil, errEnded
	}
	out := make([]int, 0, len(names))
	for _, n := range names {
		if tid, err := strconv.Atoi(n); err == nil {
			out = append(out, tid)
		}
	}
	return out, nil
}

func ptrace(req, tid int, data uintptr) syscall.Errno {
	_, _, e := syscall.RawSyscall6(syscall.SYS_PTRACE, uintptr(req), uintptr(tid), 0, data, 0, 0)
	return e
}

// ended reports whether a thread is over. A main thread that ended stays in
// the list until the others have too, and never reports a stop.
func ended(pid, tid int) bool {
	f := stat(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid))
	return len(f) == 0 || f[0] == "Z" || f[0] == "X"
}

// stat returns the state of a process or thread, its parent and so on: what
// follows the name, which is in parentheses.
func stat(path string) []string {
	b, _ := os.ReadFile(path)
	return strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
}

func parent(pid int) int {
	if f := stat(fmt.Sprintf("/proc/%d/stat", pid)); len(f) > 1 {
		n, _ := strconv.Atoi(f[1])
		return n
	}
	return 0
}

// PIDFD returns a file that stands for a process. Unlike the number, it never
// means another one later.
func PIDFD(pid int) (int, error) {
	fd, _, e := syscall.Syscall(sysPidfdOpen, uintptr(pid), 0, 0)
	if e != 0 {
		return -1, e
	}
	syscall.CloseOnExec(int(fd))
	return int(fd), nil
}

// Wait waits for a program to end. An ordinary wait would also take the
// reports that its threads have stopped, which the tracer needs, so this
// watches for the end in another way first.
func Wait(cmd *exec.Cmd) error {
	if fd, err := PIDFD(cmd.Process.Pid); err == nil {
		if err := Over(cmd.Process.Pid, fd); err != nil {
			return err
		}
	}
	return cmd.Wait()
}

// Over waits until a process ends, and closes its PIDFD. It returns ErrHeld if
// it was killed and a debugger hides that.
func Over(pid, fd int) error {
	done := make(chan struct{})
	go func() {
		WaitFD(fd)
		syscall.Close(fd)
		close(done)
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for was := false; ; {
		select {
		case <-done:
			return nil
		case <-tick.C:
			now := dead(pid)
			if was && now {
				return ErrHeld
			}
			was = now
		}
	}
}

// Ended reports whether nothing of a process runs any more.
func Ended(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH || dead(pid) }

// dead reports whether all threads of a process are over.
func dead(pid int) bool {
	if !ended(pid, pid) {
		return false
	}
	tasks, err := (&tracer{pid: pid}).tids()
	return err == nil && !slices.ContainsFunc(tasks, func(tid int) bool { return !ended(pid, tid) })
}

// WaitFD waits until the process of a PIDFD ends.
func WaitFD(fd int) {
	p := struct {
		fd      int32
		events  int16
		revents int16
	}{fd: int32(fd), events: pollIn}
	for p.revents == 0 {
		_, _, e := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&p)), 1, 0, 0, 0, 0)
		if e != 0 && e != syscall.EINTR {
			break
		}
	}
}
