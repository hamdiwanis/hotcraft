// Package winproc changes a running program on Windows from outside. Nothing of hotcraft is
// in the program.
package winproc

import (
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel = syscall.NewLazyDLL("kernel32.dll")
	psapi  = syscall.NewLazyDLL("psapi.dll")
	ntdll  = syscall.NewLazyDLL("ntdll.dll")

	openProcess     = kernel.NewProc("OpenProcess")
	processorOf     = kernel.NewProc("IsWow64Process2")
	allocate        = kernel.NewProc("VirtualAllocEx")
	protect         = kernel.NewProc("VirtualProtectEx")
	query           = kernel.NewProc("VirtualQueryEx")
	readMemory      = kernel.NewProc("ReadProcessMemory")
	writeMemory     = kernel.NewProc("WriteProcessMemory")
	flush           = kernel.NewProc("FlushInstructionCache")
	newRemoteThread = kernel.NewProc("CreateRemoteThread")
	suspend         = kernel.NewProc("SuspendThread")
	resume          = kernel.NewProc("ResumeThread")
	getContext      = kernel.NewProc("GetThreadContext")
	setPriority     = kernel.NewProc("SetThreadPriority")
	threadID        = kernel.NewProc("GetThreadId")
	policyOf        = kernel.NewProc("GetProcessMitigationPolicy")
	allowTargets    = syscall.NewLazyDLL("kernelbase.dll").NewProc("SetProcessValidCallTargets")
	listModules     = psapi.NewProc("EnumProcessModules")
	moduleFileName  = psapi.NewProc("GetModuleFileNameExW")
	moduleInfo      = psapi.NewProc("GetModuleInformation")
	nextThread      = ntdll.NewProc("NtGetNextThread")
	newThread       = ntdll.NewProc("NtCreateThreadEx")
	newStateChange  = ntdll.NewProc("NtCreateProcessStateChange")
	changeState     = ntdll.NewProc("NtChangeProcessState")
)

// Process is a running program.
type Process struct {
	PID    uint32
	handle uintptr
	tables []Table // of what was loaded into it
	caller uint64  // see callFunction
	room   uint64
}

func Open(pid uint32) (*Process, error) {
	const all = 0x1fffff
	h, _, err := openProcess.Call(all, 0, uintptr(pid))
	if h == 0 {
		return nil, fmt.Errorf("hcc may not open the program: %w", err)
	}
	p := &Process{PID: pid, handle: h}
	const amd64 = 0x8664
	var is, system uint16
	if processorOf.Find() == nil {
		if ok, _, _ := processorOf.Call(h, uintptr(unsafe.Pointer(&is)), uintptr(unsafe.Pointer(&system))); ok != 0 && (is != 0 || system != amd64) {
			p.Close()
			return nil, errors.New("only 64-bit programs for x86-64 can be changed")
		}
	}
	return p, nil
}

func (p *Process) Close() error { return syscall.CloseHandle(syscall.Handle(p.handle)) }

func (p *Process) Read(at uint64, n int) ([]byte, error) {
	b := make([]byte, n)
	if n == 0 {
		return b, nil
	}
	if ok, _, err := readMemory.Call(p.handle, uintptr(at), uintptr(unsafe.Pointer(&b[0])), uintptr(n), 0); ok == 0 {
		return nil, fmt.Errorf("reading %d bytes at %#x: %w", n, at, err)
	}
	return b, nil
}

// Write changes memory, also where the program itself can't.
func (p *Process) Write(at uint64, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	pages, err := p.pages(at, uint64(len(b)))
	if err != nil {
		return err
	}
	const readWrite, runReadWrite, executable, writable = 0x04, 0x40, 0xf0, 0xcc
	for _, r := range pages {
		if r.protect&writable != 0 {
			continue
		}
		to := uint32(readWrite)
		if r.protect&executable != 0 {
			to = runReadWrite // another thread may be on the same page
		}
		if err := p.protect(r.from, r.size, to); err != nil {
			return err
		}
		defer p.protect(r.from, r.size, r.protect)
	}
	ok, _, err := writeMemory.Call(p.handle, uintptr(at), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0)
	if ok == 0 {
		return fmt.Errorf("writing %d bytes at %#x: %w", len(b), at, err)
	}
	flush.Call(p.handle, uintptr(at), uintptr(len(b)))
	return nil
}

func (p *Process) protect(at, n uint64, to uint32) error {
	var old uint32
	if ok, _, err := protect.Call(p.handle, uintptr(at), uintptr(n), uintptr(to), uintptr(unsafe.Pointer(&old))); ok == 0 {
		return fmt.Errorf("the system doesn't let hcc change the code of the program: %w", err)
	}
	return nil
}

// region is memory that is the same throughout.
type region struct {
	from, size     uint64
	state, protect uint32
}

const (
	free     = 0x10000
	reserved = 0x2000
)

func (p *Process) region(at uint64) (r region, err error) {
	var info struct {
		base, allocation uint64
		first, _         uint32
		size             uint64
		state, protect   uint32
		_, _             uint32
	}
	if n, _, err := query.Call(p.handle, uintptr(at), uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); n == 0 {
		return region{}, fmt.Errorf("no memory at %#x: %w", at, err)
	}
	return region{info.base, info.size, info.state, info.protect}, nil
}

// pages returns what the memory in a range is now.
func (p *Process) pages(at, n uint64) (out []region, err error) {
	for to := at + n; at < to; {
		r, err := p.region(at)
		if err != nil {
			return nil, err
		} else if r.state == free || r.state == reserved {
			return nil, fmt.Errorf("no memory at %#x", at)
		}
		end := min(r.from+r.size, to)
		r.from, r.size = at, end-at
		out, at = append(out, r), end
	}
	return out, nil
}

// Room gets memory for code, and after it for data. All of it is at or behind from and ends before
// to.
func (p *Process) Room(from, to, code, data uint64) (uint64, error) {
	const step, reserve, commit, readWrite, readRun = 1 << 16, 0x2000, 0x1000, 0x04, 0x20
	size := code + data
	for at := (from + step - 1) &^ (step - 1); at+size <= to; {
		r, err := p.region(at)
		if err != nil {
			break
		}
		end := r.from + r.size
		if r.state != free || at+size > end {
			at = (end + step - 1) &^ (step - 1)
			continue
		}
		if got, _, _ := allocate.Call(p.handle, uintptr(at), uintptr(size), reserve, readWrite); uint64(got) != at {
			at += step // something else took it just now
			continue
		}
		for _, part := range []struct{ at, size, how uint64 }{{at, code, readRun}, {at + code, data, readWrite}} {
			if part.size == 0 {
				continue
			}
			if got, _, err := allocate.Call(p.handle, uintptr(part.at), uintptr(part.size), commit, uintptr(part.how)); got == 0 {
				if p.Forbids() {
					return 0, errors.New("the program forbids new code (Arbitrary Code Guard)")
				}
				return 0, fmt.Errorf("no memory for new code: %w", err)
			}
		}
		return at, nil
	}
	return 0, errors.New("the program has no free memory near its code")
}

func (p *Process) policy(which uintptr) uint32 {
	var is uint32
	policyOf.Call(p.handle, which, uintptr(unsafe.Pointer(&is)), 4)
	return is
}

// Forbids reports whether the program has the system refuse all new code.
func (p *Process) Forbids() bool { const dynamicCode = 2; return p.policy(dynamicCode)&1 != 0 }

// Guarded reports whether Windows ends the program if it calls something through a pointer that
// its linker didn't allow (Control Flow Guard).
func (p *Process) Guarded() bool { const flowGuard = 7; return p.policy(flowGuard)&1 != 0 }

// Allow lets a guarded program call these through pointers, if they are functions. New code may be
// called from the start.
func (p *Process) Allow(functions []uint64) error {
	const page, executable = 4096, 0xf0
	if !p.Guarded() {
		return nil
	}
	for _, f := range functions {
		if r, err := p.region(f); err != nil || r.protect&executable == 0 {
			continue // a variable
		}
		if f%16 != 0 {
			return fmt.Errorf("the program is built with /guard:cf, which doesn't allow pointers to the function at %#x", f)
		}
		target := [2]uint64{f % page, 1}
		if ok, _, err := allowTargets.Call(p.handle, uintptr(f&^(page-1)), page, 1, uintptr(unsafe.Pointer(&target))); ok == 0 {
			return fmt.Errorf("SetProcessValidCallTargets for %#x: %w", f, err)
		}
	}
	return nil
}

// Modules returns what the process has loaded, the program first.
func (p *Process) Modules() ([]Module, error) {
	list := make([]uintptr, 1024)
	for {
		var need uint32
		if ok, _, err := listModules.Call(p.handle, uintptr(unsafe.Pointer(&list[0])), 8*uintptr(len(list)), uintptr(unsafe.Pointer(&need))); ok == 0 {
			return nil, fmt.Errorf("EnumProcessModules: %w", err)
		}
		if n := int(need / 8); n <= len(list) {
			list = list[:n]
			break
		}
		list = make([]uintptr, 2*len(list))
	}
	var out []Module
	for _, m := range list {
		name := make([]uint16, 32768)
		moduleFileName.Call(p.handle, m, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
		var info struct {
			base  uint64
			size  uint32
			_     uint32
			entry uint64
		}
		if ok, _, _ := moduleInfo.Call(p.handle, m, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); ok == 0 {
			continue // it is being unloaded
		}
		out = append(out, Module{uint64(m), uint64(info.size), syscall.UTF16ToString(name)})
	}
	return out, nil
}

// Libraries reads what all modules offer.
func (p *Process) Libraries() (Libraries, error) {
	list, err := p.Modules()
	if err != nil {
		return nil, err
	}
	var out Libraries
	for _, m := range list {
		l, err := readModule(p, m)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil, errors.New("the program has loaded nothing yet")
	}
	return out, nil
}

// callFunction is the code at Process.caller. Its argument points to a function, four arguments
// and room for the result.
var callFunction = []byte{
	0x53,                   // push rbx
	0x48, 0x83, 0xec, 0x20, // sub  rsp, 32
	0x48, 0x89, 0xcb, // mov  rbx, rcx
	0x48, 0x8b, 0x4b, 0x08, // mov  rcx, [rbx+8]
	0x48, 0x8b, 0x53, 0x10, // mov  rdx, [rbx+16]
	0x4c, 0x8b, 0x43, 0x18, // mov  r8, [rbx+24]
	0x4c, 0x8b, 0x4b, 0x20, // mov  r9, [rbx+32]
	0xff, 0x13, // call [rbx]
	0x48, 0x89, 0x43, 0x28, // mov  [rbx+40], rax
	0x48, 0x83, 0xc4, 0x20, // add  rsp, 32
	0x5b,       // pop  rbx
	0x31, 0xc0, // xor  eax, eax
	0xc3, // ret
}

// ErrSlow means that a function that the program was asked to run hasn't returned yet.
var ErrSlow = errors.New("the program didn't get done with what hcc asked it to run")

// Call runs a function of the program in a thread of its own. With quiet, no library is told about that
// thread, so the function may only be one of the system's that doesn't mind. The program must not
// be stopped.
func (p *Process) Call(quiet bool, limit time.Duration, fn uint64, args ...uint64) (uint64, error) {
	const page = 4096
	if p.caller == 0 {
		at, err := p.Room(1<<16, 1<<47-1, page, page)
		if err != nil {
			return 0, err
		}
		if err := p.Write(at, callFunction); err != nil {
			return 0, err
		}
		p.caller, p.room = at, at+page
	}
	room := p.room
	b := make([]byte, 48)
	for i, v := range append([]uint64{fn}, args...) {
		le.PutUint64(b[8*i:], v)
	}
	if err := p.Write(room, b); err != nil {
		return 0, err
	}
	t, err := p.start(quiet, p.caller, room)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(syscall.Handle(t))
	if r, _ := syscall.WaitForSingleObject(syscall.Handle(t), uint32(limit.Milliseconds())); r != 0 {
		p.caller = 0 // that one still uses it
		return 0, ErrSlow
	}
	if b, err = p.Read(room+40, 8); err != nil {
		return 0, err
	}
	return le.Uint64(b), nil
}

func (p *Process) start(quiet bool, code, argument uint64) (t uintptr, err error) {
	const all, untold = 0x1fffff, 2
	if quiet && newThread.Find() == nil {
		if status, _, _ := newThread.Call(uintptr(unsafe.Pointer(&t)), all, 0, p.handle, uintptr(code), uintptr(argument), untold, 0, 0, 0, 0); status == 0 {
			return t, nil
		}
	}
	if t, _, err = newRemoteThread.Call(p.handle, 0, 0, uintptr(code), uintptr(argument), 0, 0); t == 0 {
		return 0, fmt.Errorf("the system doesn't let hcc run something in the program: %w", err)
	}
	return t, nil
}

// Learn tells the program's libraries how to leave new code, for exceptions. add is where
// RtlAddFunctionTable is, and the table is already in the program.
func (p *Process) Learn(add uint64, t Table, at uint64) error {
	ok, err := p.Call(true, 5*time.Second, add, at, uint64(len(t.Entries)/12), t.Base)
	if err == nil && ok&0xff == 0 {
		err = errors.New("the system didn't take the unwind information of new code")
	}
	if err == nil {
		p.tables = append(p.tables, t)
	}
	return err
}

// Stack is where a thread is.
type Stack struct {
	Thread uint32
	Calls  []Call // the latest first
	Cut    bool   // there are more, which can't be found
}

// ErrBusy means that Do gave up, as a thread was always where it must not be.
var ErrBusy = errors.New("a thread is still in old code")

// Do stops all threads, runs f, and lets them go on. It tries again for as long as limit if busy says that a
// thread must not be there. It returns how long the program stood still at last. f must not use Call.
func (p *Process) Do(limit time.Duration, busy func(Stack) bool, f func([]Stack) error) (time.Duration, error) {
	tables, err := p.unwinding()
	if err != nil {
		return 0, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const atOnce, usual = 15, 0 // the program stands still for longer if others run first
	setPriority.Call(^uintptr(1), atOnce)
	defer setPriority.Call(^uintptr(1), usual)
	for end := time.Now().Add(limit); ; {
		began := time.Now()
		stacks, goOn, err := p.stop(tables)
		if err == nil {
			if busy != nil && slices.ContainsFunc(stacks, busy) {
				err = ErrBusy
			} else {
				err = f(stacks)
			}
		}
		goOn()
		stood := time.Since(began)
		if err != ErrBusy || time.Now().After(end) {
			return stood, err
		}
		time.Sleep(time.Millisecond)
	}
}

// unwinding returns how to leave all code of the process, sorted.
func (p *Process) unwinding() (out []*Table, err error) {
	modules, err := p.Modules()
	if err != nil {
		return nil, err
	}
	for _, m := range modules {
		l := &loaded{Module: m}
		head, err := p.Read(m.Base, 4096)
		if err != nil {
			return nil, err
		}
		l.head = head[le.Uint32(head[0x3c:])+24+112:]
		_, b, err := l.part(p, dirUnwind)
		if err != nil {
			return nil, err
		}
		out = append(out, &Table{Base: m.Base, From: m.Base, To: m.Base + m.Size, Entries: b})
	}
	for i := range p.tables {
		out = append(out, &p.tables[i])
	}
	sortTables(out)
	return out, nil
}

// stop suspends all threads and finds out where they are. goOn has to be called also after an
// error.
func (p *Process) stop(tables []*Table) (out []Stack, goOn func(), err error) {
	thaw := p.freeze()
	var held, ended []uintptr
	goOn = func() {
		for _, h := range held {
			resume.Call(h)
		}
		for _, h := range append(held, ended...) {
			syscall.CloseHandle(syscall.Handle(h))
		}
		thaw()
	}
	const access = 0x5a
	for last := uintptr(0); ; { // new threads come at the end of this list
		var next uintptr
		if status, _, _ := nextThread.Call(p.handle, last, access, 0, 0, uintptr(unsafe.Pointer(&next))); status != 0 {
			const noMore = 0x8000001a
			if uint32(status) != noMore {
				return nil, goOn, fmt.Errorf("the threads of the program can't be listed (%#x)", uint32(status))
			}
			break
		}
		if n, _, _ := suspend.Call(next); int32(n) < 0 {
			ended = append(ended, next)
		} else {
			held = append(held, next)
		}
		last = next
	}
	w := &walker{Memory: &cache{p, map[uint64][]byte{}}, tables: tables}
	for _, h := range held {
		r, err := registers(h)
		if err != nil {
			return nil, goOn, err
		}
		id, _, _ := threadID.Call(h)
		calls, all := w.walk(r)
		out = append(out, Stack{uint32(id), calls, !all})
	}
	return out, goOn, nil
}

// freeze stops the process in a way that ends if hcc ends. Older versions of Windows
// don't have that.
func (p *Process) freeze() (thaw func()) {
	const all, stop, goOn = 0x1f0001, 0, 1
	var h uintptr
	if newStateChange.Find() != nil || changeState.Find() != nil {
		return func() {}
	}
	if status, _, _ := newStateChange.Call(uintptr(unsafe.Pointer(&h)), all, 0, p.handle, 0); status != 0 {
		return func() {}
	}
	if status, _, _ := changeState.Call(h, p.handle, stop, 0, 0, 0); status != 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return func() {}
	}
	return func() {
		changeState.Call(h, p.handle, goOn, 0, 0, 0)
		syscall.CloseHandle(syscall.Handle(h))
	}
}

// registers waits until a thread has stopped.
func registers(h uintptr) (r Registers, err error) {
	const control, size, flags, first, pc = 0x100003, 1232, 48, 120, 248
	room := make([]byte, size+16)
	c := room[-uintptr(unsafe.Pointer(&room[0]))&15:][:size]
	le.PutUint32(c[flags:], control)
	if ok, _, err := getContext.Call(h, uintptr(unsafe.Pointer(&c[0]))); ok == 0 {
		return r, fmt.Errorf("where a thread is can't be found out: %w", err)
	}
	for i := range r.R {
		r.R[i] = le.Uint64(c[first+8*i:])
	}
	r.PC = le.Uint64(c[pc:])
	return r, nil
}

// cache reads each page of a stopped process once.
type cache struct {
	Memory
	pages map[uint64][]byte
}

func (c *cache) Read(at uint64, n int) ([]byte, error) {
	const size = 4096
	out := make([]byte, 0, n)
	for len(out) < n {
		page := at &^ (size - 1)
		b, ok := c.pages[page]
		if !ok {
			var err error
			if b, err = c.Memory.Read(page, size); err != nil {
				return nil, err
			}
			c.pages[page] = b
		}
		b = b[at-page:]
		b = b[:min(len(b), n-len(out))]
		out, at = append(out, b...), at+uint64(len(b))
	}
	return out, nil
}

// Jump is what to write over the start of a function.
type Jump struct{ At, To uint64 }

const jumpSize = 5

// Redirect has functions begin with a jump. It waits until no thread is in the middle of those bytes.
func (p *Process) Redirect(limit time.Duration, jumps []Jump) (time.Duration, error) {
	jumps = slices.Clone(jumps)
	slices.SortFunc(jumps, func(a, b Jump) int { return cmp.Compare(a.At, b.At) })
	inside := func(s Stack) bool {
		return slices.ContainsFunc(s.Calls, func(c Call) bool {
			i, _ := slices.BinarySearchFunc(jumps, c.PC, func(j Jump, pc uint64) int { return cmp.Compare(j.At, pc) })
			return i > 0 && c.PC < jumps[i-1].At+jumpSize
		})
	}
	var code [][]byte
	for _, j := range jumps {
		d := int64(j.To - j.At - jumpSize)
		if d != int64(int32(d)) {
			return 0, fmt.Errorf("the new code is too far from %#x", j.At)
		}
		code = append(code, le.AppendUint32([]byte{0xe9}, uint32(d)))
	}
	return p.Do(limit, inside, func([]Stack) error {
		was := make([][]byte, len(jumps))
		for i, j := range jumps {
			var err error
			if was[i], err = p.Read(j.At, jumpSize); err != nil {
				return err
			}
		}
		for i, j := range jumps {
			if err := p.Write(j.At, code[i]); err != nil {
				for k := range i {
					if p.Write(jumps[k].At, was[k]) != nil {
						return errors.Join(ErrPartly, err)
					}
				}
				return err
			}
		}
		return nil
	})
}

// ErrPartly means that only some of the jumps are there.
var ErrPartly = errors.New("the system stopped hcc in the middle of a change")
