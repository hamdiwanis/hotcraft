package pause

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"syscall"
	"time"
	"unsafe"
)

const (
	ptraceGetRegSet  = 0x4204
	ptraceSetRegSet  = 0x4205
	ptraceGetSigMask = 0x420a
	ptraceSetSigMask = 0x420b

	stackSize = 256 << 10
	stateRoom = 64 << 10 // for the FPU's state

	// StubRoom is how much unused space Borrow needs in the program's code.
	StubRoom = 256
)

var pageSize = uint64(os.Getpagesize())

// ErrBusy means that no thread is at a point where it can be borrowed.
var ErrBusy = error(retry("every thread is busy"))

// A Stopped thread and its registers.
type Stopped struct {
	TID   int
	Regs  syscall.PtraceRegs
	Waits bool   // it is in a system call
	Call  uint64 // which one
	Arg   uint64 // and its second argument
}

// Borrowed is a thread of another program that works for hotcraft for a
// moment, and goes on afterwards as if nothing had happened.
type Borrowed struct {
	Code, Data uint64 // a page and more for the caller, which has to free all of Region
	Region     [2]uint64

	t      *tracer
	th     *thread
	others func() // lets the other threads go on
	mem    *os.File
	gate   uint64 // a system call instruction that the thread can go back from
	regs   syscall.PtraceRegs
	mask   uint64
	state  []byte
	stuck  bool
	held   []syscall.Signal
}

func address() unsafe.Pointer // of borrowed, in assembly

func stub() []byte { return unsafe.Slice((*byte)(address()), StubRoom) }

// Borrow stops a program, lets pick choose one of its threads, and use work
// with it. If pick returns ErrBusy it tries again a little later. The other
// threads stand still too, unless the borrowed one has to wait for one of them.
// If ctx ends, so does the search. pick also returns the address of StubRoom bytes that can run as code and that
// nothing uses. room is how much memory use needs.
func Borrow(ctx context.Context, pid int, room uint64, pick func([]Stopped) (int, uint64, error), use func(*Borrowed) error) (d time.Duration, err error) {
	t := newTracer(pid, 0)
	defer t.Close()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Duration(1+rand.IntN(5)) * time.Millisecond) {
		t.call(func() {
			if t.settle(); len(t.late) > 0 {
				err = errWaits
				return
			}
			start := time.Now()
			err = t.borrow(room, pick, use)
			d = time.Since(start)
			t.repeat()
		})
		if !errors.Is(err, errAgain) || time.Now().After(end) {
			return d, err
		} else if ctx.Err() != nil {
			return d, context.Cause(ctx)
		}
	}
}

func (t *tracer) borrow(room uint64, pick func([]Stopped) (int, uint64, error), use func(*Borrowed) error) error {
	threads, err := t.stop()
	defer func() { t.resume(threads) }()
	if err == nil {
		err = t.check(threads, nil)
	}
	if err != nil {
		return err
	}
	var at []Stopped
	for _, th := range threads {
		s := Stopped{TID: th.tid}
		if !th.gone && th.signal == 0 && syscall.PtraceGetRegs(th.tid, &s.Regs) == nil && s.look() {
			at = append(at, s)
			if th.tid == t.pid { // the best one, if it can be used
				at[0], at[len(at)-1] = at[len(at)-1], at[0]
			}
		}
	}
	i, unused, err := pick(at)
	if err != nil {
		return err
	}
	mem, err := os.OpenFile(Proc(t.pid, "mem"), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer mem.Close()
	n := slices.IndexFunc(threads, func(th *thread) bool { return th.tid == at[i].TID })
	b := &Borrowed{t: t, th: threads[n], mem: mem, gate: unused, regs: at[i].Regs}
	b.others = func() {
		t.resume(slices.Delete(slices.Clone(threads), n, n+1))
		threads = []*thread{b.th}
		b.others = func() {}
	}
	err = b.lend(room, use)
	t.resume(threads)
	threads = nil
	for _, sig := range b.held {
		syscall.Tgkill(t.pid, b.th.tid, sig)
	}
	return err
}

func (b *Borrowed) lend(room uint64, use func(*Borrowed) error) (err error) {
	if b.state, err = vectors(b.th.tid); err != nil {
		return fmt.Errorf("the registers of this CPU can't be saved: %w", err)
	}
	if e := ptraceAt(ptraceGetSigMask, b.th.tid, 8, unsafe.Pointer(&b.mask)); e != 0 {
		return e
	}
	defer b.giveBack()

	// First the thread's way back, then new memory for the rest: code, the
	// FPU's state, the caller's part, a stack.
	gate := uint64(bytes.Index(stub(), systemCall))
	was := make([]byte, StubRoom)
	if err := errors.Join(b.Read(b.gate, was), b.wayBack(0), b.Write(b.gate, stub())); err != nil {
		return err
	}
	unused := b.gate
	b.gate += gate
	data := pageSize + stateRoom
	size := data + (room+pageSize-1)&^(pageSize-1) + stackSize
	at, err := b.Syscall(syscall.SYS_MMAP, 0, size, syscall.PROT_READ|syscall.PROT_EXEC,
		syscall.MAP_PRIVATE|syscall.MAP_ANON|syscall.MAP_NORESERVE, ^uint64(0), 0)
	if err != nil {
		return errors.Join(fmt.Errorf("the program can't get memory for new code: %w", err), b.Write(unused, was))
	}
	b.Region = [2]uint64{at, size}
	b.Code, b.Data = at+pageSize/2, at+data
	defer func() {
		if err != nil && !b.stuck {
			b.Syscall(syscall.SYS_MUNMAP, at, size)
		}
	}()
	if err := errors.Join(b.Write(at+pageSize, b.state), b.wayBack(at+pageSize), b.Write(at, stub())); err != nil {
		return err
	}
	b.gate = at + gate
	if _, err := b.Syscall(syscall.SYS_MPROTECT, at+pageSize, size-pageSize, syscall.PROT_READ|syscall.PROT_WRITE); err != nil {
		return err
	}
	if err := b.Write(unused, was); err != nil {
		return err
	}
	return use(b)
}

func (b *Borrowed) Write(at uint64, p []byte) error {
	_, err := b.mem.WriteAt(p, int64(at))
	return err
}

func (b *Borrowed) Read(at uint64, p []byte) error {
	_, err := b.mem.ReadAt(p, int64(at))
	return err
}

// Syscall makes one system call.
func (b *Borrowed) Syscall(nr uint64, args ...uint64) (uint64, error) {
	r := b.regs
	b.prepare(&r, nr, args)
	if err := syscall.PtraceSetRegs(b.th.tid, &r); err != nil {
		return 0, err
	}
	b.mute()
	for range 2 { // it stops before and after the call
		if err := b.run(syscall.PTRACE_SYSCALL, false); err != nil {
			return 0, err
		}
	}
	if err := syscall.PtraceGetRegs(b.th.tid, &r); err != nil {
		return 0, err
	}
	got := result(&r)
	if e := -int64(got); e > 0 && e < 4096 {
		return 0, syscall.Errno(e)
	}
	return got, nil
}

// mute makes signals wait until the thread is back, except those for its own
// mistakes. The thread must know its way back by then, as that ends it.
func (b *Borrowed) mute() {
	all := ^uint64(0)
	for _, s := range faults {
		all &^= 1 << (s - 1)
	}
	ptraceAt(ptraceSetSigMask, b.th.tid, 8, unsafe.Pointer(&all))
}

// Call calls a function.
func (b *Borrowed) Call(fn uint64, args ...uint64) (uint64, error) {
	r := b.regs
	b.prepareCall(&r, fn, args)
	if err := syscall.PtraceSetRegs(b.th.tid, &r); err != nil {
		return 0, err
	}
	for r.PC() != b.gate+uint64(len(systemCall)) {
		if err := b.run(syscall.PTRACE_SYSCALL, false); err != nil {
			return 0, err
		}
		if err := syscall.PtraceGetRegs(b.th.tid, &r); err != nil {
			return 0, err
		}
	}
	return returned(&r), b.run(syscall.PTRACE_SYSCALL, false)
}

// faults are the signals of a mistake in the code that runs.
var faults = []syscall.Signal{syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGILL, syscall.SIGFPE, syscall.SIGTRAP}

// run lets the thread go on to its next system call, or to the stop that was
// asked for.
func (b *Borrowed) run(req int, asked bool) error {
	if e := ptrace(req, b.th.tid, 0); e != 0 {
		return b.ended()
	}
	start := time.Now()
	for n := 0; ; n++ {
		ws, err := b.t.report(b.th)
		switch sig := ws.StopSignal(); {
		case err != nil || b.th.gone:
			return b.ended()
		case !ws.Stopped():
			// It may need a lock that another thread has.
			if d := time.Since(start); d > 10*time.Second && !asked {
				b.stuck = true
				return errors.New("a thread of the program waited too long for another one")
			} else if d > 5*time.Millisecond {
				b.others()
			}
			if n > 100 {
				time.Sleep(20 * time.Microsecond)
			}
		case uint32(ws)>>16 == eventStop:
			if asked {
				return nil
			}
			ptrace(req, b.th.tid, 0)
		case int(sig) == atCall:
			if !asked {
				return nil
			}
			ptrace(req, b.th.tid, 0)
		default:
			if slices.Contains(faults, sig) && b.fault() && !asked {
				return fmt.Errorf("a function of the program failed: %v", sig)
			}
			b.held = append(b.held, sig)
			ptrace(req, b.th.tid, 0)
		}
	}
}

func (b *Borrowed) ended() error {
	b.th.gone = true
	return errEnded
}

// fault reports whether the signal that stopped the thread comes from the
// kernel, not from another program.
func (b *Borrowed) fault() bool {
	var info [128]byte
	e := ptraceAt(syscall.PTRACE_GETSIGINFO, b.th.tid, 0, unsafe.Pointer(&info))
	return e == 0 && int32(binary.LittleEndian.Uint32(info[8:])) > 0
}

// giveBack puts the thread back to where it was. A system call that it waited
// in goes on only if that happens in the kind of stop it was found in. If it is
// stuck, it finds its own way back later.
func (b *Borrowed) giveBack() {
	if b.th.gone {
		return
	}
	ptrace(ptraceInterrupt, b.th.tid, 0)
	if b.stuck {
		b.th.stopped = false // resume waits for that stop
		return
	}
	if b.run(syscall.PTRACE_CONT, true) != nil {
		return
	}
	ptraceAt(ptraceSetSigMask, b.th.tid, 8, unsafe.Pointer(&b.mask))
	b.goHome()
}

func getSet(tid, kind, room int) ([]byte, error) {
	b := make([]byte, room)
	v := syscall.Iovec{Base: &b[0], Len: uint64(room)}
	if e := ptraceAt(ptraceGetRegSet, tid, uintptr(kind), unsafe.Pointer(&v)); e != 0 {
		return nil, e
	}
	return b[:v.Len], nil
}

func setSet(tid, kind int, b []byte) syscall.Errno {
	v := syscall.Iovec{Base: &b[0], Len: uint64(len(b))}
	return ptraceAt(ptraceSetRegSet, tid, uintptr(kind), unsafe.Pointer(&v))
}

func ptraceAt(req, tid int, addr uintptr, data unsafe.Pointer) syscall.Errno {
	_, _, e := syscall.RawSyscall6(syscall.SYS_PTRACE, uintptr(req), uintptr(tid), addr, uintptr(data), 0, 0)
	return e
}
