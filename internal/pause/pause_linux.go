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
	cldTraced = 4 // CLD_TRAPPED

	sysPidfdOpen = 434
	pollIn       = 1
)

type tracer struct {
	pid, except int
	main        int // hotcraft's own main thread
	calls       chan func()
	// late are threads that didn't stop in time, or ended while stopped.
	// They still have to be let go, or collected.
	late     []*thread
	now      []*thread // stopped at the moment
	child    bool
	loaded   []Frame
	patience time.Duration // for a thread that waits in the kernel
	over     bool          // the program ended or replaced itself
	leaves   bool          // all threads are to go on at the same moment
}

type thread struct {
	tid     int
	told    bool // the kernel asks it whether the program ignores a signal
	stopped bool
	gone    bool
	signal  int  // to deliver when it goes on
	asked   bool // it stopped only because hotcraft told it to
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

// stuck is how long the kernel takes at most for something that isn't waiting.
var stuck = 20 * time.Millisecond

func newTracer(pid, except int) *tracer {
	t := &tracer{pid: pid, except: except, main: os.Getpid(), calls: make(chan func()), child: parent(pid) == os.Getpid(), patience: stuck}
	go t.run(0)
	return t
}

// run makes all ptrace calls: only the thread that attached may make them. It
// starts when the thread before has ended, which this one does when it returns.
func (t *tracer) run(before int) {
	runtime.LockOSThread()
	me := syscall.Gettid()
	if me == t.main || forked(t.main, me) {
		// This one can't end: for a process, the thread that started it is its
		// parent (see PR_SET_PDEATHSIG).
		elsewhere := make(chan struct{})
		go func() {
			close(elsewhere)
			t.run(before)
		}()
		<-elsewhere
		runtime.UnlockOSThread()
		return
	}
	t.ended(before)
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
		if t.over || t.leaves || len(t.late) > 0 && !slices.ContainsFunc(t.late, func(th *thread) bool { return !th.inside() }) {
			// Ending is the only way to let go of a thread without waking it, of
			// one that has another number since an exec, or of all at once.
			t.late, t.over, t.leaves = nil, false, false
			go t.run(me)
			return
		}
	}
}

func (t *tracer) Close() { close(t.calls) }

// end closes t and waits until it holds no thread any more. Another tracer
// couldn't stop that one.
func (t *tracer) end() {
	var last int
	t.call(func() { last = syscall.Gettid() })
	t.Close()
	t.ended(last)
}

// ended waits until a thread of hcc has ended, and let go of all it held.
func (t *tracer) ended(tid int) {
	for n := 0; syscall.Tgkill(t.main, tid, 0) == nil; n++ {
		if n < 100 {
			runtime.Gosched()
		} else {
			time.Sleep(50 * time.Microsecond)
		}
	}
}

func (t *tracer) Do(busy Busy, f func() error) (d time.Duration, err error) {
	patience := stuck
	for last := time.Now().Add(5 * time.Second); time.Now().Before(last); time.Sleep(time.Millisecond) {
		var leaves bool
		var end time.Time
		t.call(func() {
			t.patience = patience
			d, err = t.do(busy, f)
			patience, leaves, end = t.patience, t.leaves, time.Now()
		})
		if leaves { // the next call comes when it has
			t.call(func() { d += time.Since(end) })
		}
		if !errors.Is(err, errAgain) {
			return d, err
		}
	}
	return 0, err
}

func (t *tracer) call(f func()) {
	done := make(chan struct{})
	t.calls <- func() {
		defer close(done)
		f()
	}
	<-done
}

func (t *tracer) do(busy Busy, f func() error) (time.Duration, error) {
	if t.settle(); len(t.late) > 0 {
		return 0, errWaits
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
	ready := t.ready(threads)
	if t.leaves = len(t.late) == 0 && tellsChildren; !t.leaves {
		t.detach(ready)
	}
	d := time.Since(start)
	t.repeat()
	return d, err
}

var errAgain = errors.New("try again")

// retry is a reason why something can't be done at the moment.
type retry string

func (r retry) Error() string        { return string(r) }
func (r retry) Is(target error) bool { return target == errAgain }

const (
	errWaits    = retry("a thread of the program doesn't stop: it waits in the kernel, for example for a program that it starts")
	errStays    = retry("a thread stayed at the start of a function being replaced")
	errReplaced = retry("the program replaces itself with another one (exec)")
	errHidden   = retry("hcc can't see where a thread comes back to: nothing shows where its stack ends")
)

// stop stops every thread, including those that start meanwhile. It returns
// the ones it attached to, also when it fails.
func (t *tracer) stop() ([]*thread, error) {
	var all []*thread
	seen, refused := map[int]bool{t.except: true}, 0
	var deadline time.Time // for those that start while the others are stopped
	for n := 0; ; n++ {
		tids, err := t.tids()
		if err != nil {
			return all, err
		}
		// The kernel drops a signal that the program ignores, but not if the
		// thread that is told is traced. Then the signal ends a waiting call of
		// any thread that isn't. So those that are told come when all others have
		// stopped. In the end, all are let go at the same moment, or these first.
		var others, told []*thread
		for _, tid := range tids {
			if seen[tid] || still(t.pid, tid) {
				continue
			}
			th := &thread{tid: tid, told: tid == t.pid || forked(t.pid, tid)}
			if th.told {
				told = append(told, th)
			} else {
				others = append(others, th)
			}
		}
		if len(others) == 0 || n > 2 { // these may be what starts the others
			others = append(others, told...)
		}
		first := len(all)
		for _, th := range others {
			e := t.seize(th.tid, all)
			if t.over {
				return all, ErrGone
			}
			if e == 0 {
				seen[th.tid] = true
				all = append(all, th)
				th.look(t.pid, th.tid)
			} else if e != syscall.ESRCH && !ending(t.pid, th.tid) {
				// If it ended just now, another one may have its number, as after an exec.
				if refused++; refused > 3 {
					err = fmt.Errorf("%w: thread %d, %v%s", ErrUnavailable, th.tid, e, held(t.pid, th.tid))
					break
				}
			}
		}
		fresh := all[first:]
		runs := slices.Clone(fresh) // or is about to wait
		for end := time.Now().Add(100 * time.Microsecond); len(runs) > 0 && time.Now().Before(end); {
			runs = slices.DeleteFunc(runs, func(th *thread) bool { return th.look(t.pid, th.tid) })
		}
		for _, th := range fresh {
			th.look(t.pid, th.tid)
			ptrace(ptraceInterrupt, th.tid, 0)
		}
		if err != nil {
			return all, err
		}
		for _, th := range fresh {
			if err := t.wait(th); err != nil {
				return all, err
			}
			if th.gone {
				delete(seen, th.tid)
			}
		}
		if len(fresh) == 0 && t.complete(tids, seen) {
			if t.except != 0 && ended(t.pid, t.except) {
				return all, ErrGone
			}
			return all, nil
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(time.Second)
		} else if time.Now().After(deadline) {
			return all, retry("the program starts threads faster than they can be stopped")
		}
	}
}

// seize attaches to a thread. The kernel lets this wait while the program
// replaces itself, which in turn waits until the stopped threads are collected.
func (t *tracer) seize(tid int, others []*thread) syscall.Errno {
	back, done := make(chan struct{}), make(chan struct{})
	timer := time.AfterFunc(stuck, func() {
		defer close(done)
		for {
			t.collect(others)
			select {
			case <-back:
				return
			case <-time.After(time.Millisecond):
			}
		}
	})
	_, _, e := syscall.Syscall6(syscall.SYS_PTRACE, ptraceSeize, uintptr(tid), 0, syscall.PTRACE_O_TRACESYSGOOD, 0, 0)
	close(back)
	if !timer.Stop() {
		<-done
	}
	return e
}

// collect takes note of threads that have ended. The main thread's end is the
// program's, and for Wait.
func (t *tracer) collect(threads []*thread) {
	for _, th := range threads {
		if th.gone || th.tid == t.pid {
			continue
		}
		if code, _, e := waitid(th.tid, wExited|wNoWait); over(code) || e == syscall.ECHILD {
			waitid(th.tid, wExited)
			th.gone, t.over = true, t.over || th.stopped || code == 0
		}
	}
}

// wait waits until a thread has stopped or ended.
func (t *tracer) wait(th *thread) error {
	start := time.Now()
	for n := 0; !th.gone; n++ {
		if err := t.poll(th); err != nil {
			return err
		}
		switch {
		case t.over:
			return ErrGone
		case th.stopped:
			return nil
		case time.Since(start) > time.Second:
			return retry("a thread of the program doesn't stop")
		case n < 100:
			runtime.Gosched()
			continue
		}
		switch state(t.pid, th.tid) {
		case "Z":
			th.gone = th.tid == t.pid
		case "D":
			if time.Since(start) > t.patience {
				t.patience *= 2 // it may only be a slow disk
				return errWaits
			}
		}
		time.Sleep(20 * time.Microsecond)
	}
	return nil
}

// complete reports whether a list has all threads of the program. If one ends
// meanwhile, the kernel leaves others out. Those in stopped can't end.
func (t *tracer) complete(tids []int, stopped map[int]bool) bool {
	const threads = 17
	f := stat(fmt.Sprintf("/proc/%d/stat", t.pid))
	return len(f) > threads && f[threads] == strconv.Itoa(len(tids)) &&
		!slices.ContainsFunc(tids, func(tid int) bool { return !stopped[tid] && !still(t.pid, tid) })
}

// still reports whether a thread runs nothing of the program: the main thread
// may end before the others, and io_uring has threads that stay in the kernel.
// What those are doing would fail if they were stopped.
func still(pid, tid int) bool {
	const ioWorker = 0x10 // PF_IO_WORKER
	f := stat(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid))
	if len(f) < 7 {
		return false
	}
	flags, _ := strconv.Atoi(f[6])
	return f[0] == "Z" || flags&ioWorker != 0
}

// tellsChildren is false if the kernel was built without CONFIG_PROC_CHILDREN.
var tellsChildren = func() bool {
	_, err := os.Stat("/proc/thread-self/children")
	return err == nil
}()

// forked reports whether a thread has started processes that aren't collected yet.
func forked(pid, tid int) bool {
	fd, err := syscall.Open(fmt.Sprintf("/proc/%d/task/%d/children", pid, tid), syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	var b [1]byte
	n, _ := syscall.Read(fd, b[:])
	return n > 0
}

var errEnded = errors.New("the program ended")

// poll looks whether a thread has stopped or ended.
func (t *tracer) poll(th *thread) error {
	ws, err := t.report(th)
	if err != nil || !ws.Stopped() {
		return err
	}
	th.stopped = true
	event := uint32(ws)>>16 == eventStop
	th.asked = event && ws.StopSignal() == syscall.SIGTRAP // otherwise, something like Ctrl-Z stopped the program
	if !event {
		// It stopped because a signal arrived first. That one is handed
		// on when the thread is let go.
		th.signal = int(ws.StopSignal())
	}
	repeatable(th)
	return nil
}

const nothing = syscall.WaitStatus(0xffff) // neither stopped nor ended

// report returns what the kernel has to say about a thread.
func (t *tracer) report(th *thread) (syscall.WaitStatus, error) {
	// Look before taking: if this is the whole program ending, its exit
	// status is for Wait. And a stop is never taken: the kernel would forget
	// the signal, and it would be lost if hotcraft is killed.
	code, status, e := waitid(th.tid, wExited|wStopped|wNoWait)
	if e == syscall.EINTR {
		return nothing, nil
	}
	if e != 0 {
		// Exec gives the thread that calls it the main thread's number.
		th.gone, t.over = true, t.over || th.tid != t.pid
		return nothing, nil
	}
	if code == cldTraced {
		return syscall.WaitStatus(status<<8 | 0x7f), nil
	}
	if !over(code) {
		return nothing, nil // nothing yet
	}
	var ws syscall.WaitStatus
	if th.tid == t.pid {
		th.gone = true
		if !t.child {
			syscall.Wait4(th.tid, &ws, wAll|syscall.WNOHANG, nil) // its parent hears of it only now
		}
		return nothing, errEnded
	}
	if n, err := syscall.Wait4(th.tid, &ws, wAll|syscall.WNOHANG, nil); err != nil || n == 0 {
		return nothing, nil
	}
	th.gone = true
	return ws, nil
}

// waitid asks what became of a thread. The code is 0 if there is nothing new. The
// kernel also tells of stops that nobody asked for.
func waitid(tid, what int) (code, status int32, e syscall.Errno) {
	var info [128]byte
	_, _, e = syscall.RawSyscall6(syscall.SYS_WAITID, pPID, uintptr(tid), uintptr(unsafe.Pointer(&info)), uintptr(what|wAll|syscall.WNOHANG), 0, 0)
	return *(*int32)(unsafe.Pointer(&info[8])), *(*int32)(unsafe.Pointer(&info[24])), e
}

func over(code int32) bool { return code >= cldExited && code <= cldDumped }

// check looks at where each thread is, and where it comes back to.
func (t *tracer) check(threads []*thread, busy Busy) error {
	var at []frame
	for _, th := range threads {
		if th.gone {
			continue
		}
		var r syscall.PtraceRegs
		if err := syscall.PtraceGetRegs(th.tid, &r); err != nil {
			if err == syscall.ESRCH {
				return ErrGone // killed while it was stopped
			}
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		if !native(&r) {
			return fmt.Errorf("%w: registers can't be read (emulated CPU?)", ErrUnavailable)
		}
		if busy == nil {
			continue
		}
		if busy(r.PC(), 0) {
			return errStays
		}
		f := registers(&r)
		f.own = own(th.tid, &r)
		at = append(at, f)
	}
	if len(at) == 0 {
		return nil
	}
	return t.returns(at, busy)
}

// resume lets the threads go on as if nothing had happened.
func (t *tracer) resume(threads []*thread) { t.detach(t.ready(threads)) }

// ready prepares the threads to go on, and returns those that only have to be
// let go.
func (t *tracer) ready(threads []*thread) (ready []*thread) {
	for _, th := range threads {
		switch {
		case th.gone:
		case !th.stopped || t.restart(th):
			th.stopped = false
			t.late = append(t.late, th)
		default:
			ready = append(ready, th)
		}
	}
	return ready
}

func (t *tracer) detach(threads []*thread) {
	turn := func(th *thread) int {
		switch {
		case th.told:
			return 0 // see stop
		case th.resumes:
			return 2 // it sleeps: it doesn't notice, and takes longer
		}
		return 1
	}
	for now := range 3 {
		for _, th := range threads {
			if turn(th) == now && !th.detach() {
				t.late = append(t.late, th)
			}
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
	return th.detach()
}

func (th *thread) detach() bool {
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
		th.arrive(t.pid, th.tid)
		left = append(left, th)
	}
	t.late = left
}

func (t *tracer) tids() ([]int, error) {
	var names []string
	if d, err := os.Open(fmt.Sprintf("/proc/%d/task", t.pid)); err == nil {
		names, _ = d.Readdirnames(-1)
		d.Close()
	}
	// For a moment during an exec, the list of a living program is empty.
	if len(names) == 0 && syscall.Kill(t.pid, 0) != syscall.ESRCH {
		return nil, errReplaced
	} else if len(names) == 0 {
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
	s := state(pid, tid)
	return s == "" || s == "Z" || s == "X"
}

// held says who traces a thread already, if somebody does.
func held(pid, tid int) string {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid))
	_, by, _ := strings.Cut(string(b), "\nTracerPid:\t")
	if by, _, _ = strings.Cut(by, "\n"); by == "" || by == "0" {
		return ""
	}
	return ": process " + by + " looks into it"
}

// ending reports whether a thread is over, or about to be: it runs nothing of
// the program any more. From Linux 7 on, only root may trace it then.
func ending(pid, tid int) bool {
	const exiting = 0x4 // PF_EXITING
	f := stat(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid))
	if len(f) < 7 {
		return true
	}
	flags, _ := strconv.Atoi(f[6])
	return f[0] == "Z" || f[0] == "X" || flags&exiting != 0
}

// state returns "" if there is no such thread.
func state(pid, tid int) string {
	if f := stat(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid)); len(f) > 0 {
		return f[0]
	}
	return ""
}

// stat returns the state of a process or thread, its parent and so on: what
// follows the name, which is in parentheses. os.ReadFile takes twice as long.
func stat(path string) []string {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	defer syscall.Close(fd)
	var b [2048]byte
	n, _ := syscall.Read(fd, b[:])
	s := string(b[:max(n, 0)])
	return strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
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
func PIDFD(pid int) (int, error) { return pidfd(pid, 0) }

// ThreadFD returns a file that stands for one thread (Linux 6.9).
func ThreadFD(tid int) (int, error) {
	const thread = syscall.O_EXCL // PIDFD_THREAD
	return pidfd(tid, thread)
}

func pidfd(id, flags int) (int, error) {
	fd, _, e := syscall.Syscall(sysPidfdOpen, uintptr(id), uintptr(flags), 0)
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
