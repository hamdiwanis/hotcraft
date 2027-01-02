package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel = syscall.NewLazyDLL("kernel32.dll")
	psapi  = syscall.NewLazyDLL("psapi.dll")

	openProcess    = kernel.NewProc("OpenProcess")
	allocate       = kernel.NewProc("VirtualAllocEx")
	protect        = kernel.NewProc("VirtualProtectEx")
	readMemory     = kernel.NewProc("ReadProcessMemory")
	writeMemory    = kernel.NewProc("WriteProcessMemory")
	flush          = kernel.NewProc("FlushInstructionCache")
	newThread      = kernel.NewProc("CreateRemoteThread")
	suspend        = kernel.NewProc("SuspendThread")
	resume         = kernel.NewProc("ResumeThread")
	counter        = kernel.NewProc("QueryPerformanceCounter")
	frequency      = kernel.NewProc("QueryPerformanceFrequency")
	getContext     = kernel.NewProc("GetThreadContext")
	listModules    = psapi.NewProc("EnumProcessModules")
	moduleFileName = psapi.NewProc("GetModuleFileNameExW")
	allowTargets   = syscall.NewLazyDLL("kernelbase.dll").NewProc("SetProcessValidCallTargets")
	policyOf       = kernel.NewProc("GetProcessMitigationPolicy")
	threadAfter    = syscall.NewLazyDLL("ntdll.dll").NewProc("NtGetNextThread")
)

// since returns the time after an earlier count, and the count now. Go's clock only ticks every 0.5 ms here.
func since(was int64) (time.Duration, int64) {
	var now, second int64
	counter.Call(uintptr(unsafe.Pointer(&now)))
	frequency.Call(uintptr(unsafe.Pointer(&second)))
	return time.Duration(float64(now-was) / float64(second) * 1e9), now
}

// process is a running program. Nothing of hotcraft is in it.
type process struct {
	pid    uint32
	handle uintptr
	call   uint64 // code that calls a function with four arguments and keeps the result
}

// guarded reports whether Windows ends the program if it calls something through a pointer that its
// linker didn't allow (Control Flow Guard).
func (p *process) guarded() bool {
	const flowGuard = 7
	var on uint32
	policyOf.Call(p.handle, flowGuard, uintptr(unsafe.Pointer(&on)), 4)
	return on&1 != 0
}

// allow lets the program call functions through a pointer. New memory is allowed from the start.
func (p *process) allow(functions []uint64) error {
	for _, f := range functions {
		const page = 4096
		target := [2]uint64{f % page, 1}
		if ok, _, err := allowTargets.Call(p.handle, uintptr(f&^(page-1)), page, 1, uintptr(unsafe.Pointer(&target))); ok == 0 {
			return fmt.Errorf("SetProcessValidCallTargets for %#x: %w", f, err)
		}
	}
	return nil
}

type module struct {
	base uint64
	path string
}

func open(pid uint32) (*process, error) {
	const all = 0x1fffff
	h, _, err := openProcess.Call(all, 0, uintptr(pid))
	if h == 0 {
		return nil, fmt.Errorf("OpenProcess: %w", err)
	}
	return &process{pid: pid, handle: h}, nil
}

func (p *process) read(at uint64, n int) ([]byte, error) {
	b := make([]byte, n)
	if n == 0 {
		return b, nil
	}
	if ok, _, err := readMemory.Call(p.handle, uintptr(at), uintptr(unsafe.Pointer(&b[0])), uintptr(n), 0); ok == 0 {
		return nil, fmt.Errorf("reading %d bytes at %#x: %w", n, at, err)
	}
	return b, nil
}

func (p *process) write(at uint64, b []byte) error {
	const writable = 0x40 // and executable: another thread may be on the same page
	var old, none uint32
	if ok, _, err := protect.Call(p.handle, uintptr(at), uintptr(len(b)), writable, uintptr(unsafe.Pointer(&old))); ok == 0 {
		return fmt.Errorf("VirtualProtectEx at %#x: %w", at, err)
	}
	ok, _, err := writeMemory.Call(p.handle, uintptr(at), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0)
	protect.Call(p.handle, uintptr(at), uintptr(len(b)), uintptr(old), uintptr(unsafe.Pointer(&none)))
	flush.Call(p.handle, uintptr(at), uintptr(len(b)))
	if ok == 0 {
		return fmt.Errorf("writing at %#x: %w", at, err)
	}
	return nil
}

// near gets memory after the program's file, where a jump from it reaches.
func (p *process) near(image, size uint64) (uint64, error) {
	const reserveAndCommit, writable, step, reach = 0x3000, 0x40, 1 << 16, 1 << 31
	for at := image + step; at < image+reach-size; at += step {
		if got, _, _ := allocate.Call(p.handle, uintptr(at), uintptr(size), reserveAndCommit, writable); got != 0 {
			return uint64(got), nil
		}
	}
	return 0, fmt.Errorf("no free memory near %#x", image)
}

func (p *process) modules() ([]module, error) {
	var list [1024]uintptr
	var need uint32
	if ok, _, err := listModules.Call(p.handle, uintptr(unsafe.Pointer(&list[0])), unsafe.Sizeof(list), uintptr(unsafe.Pointer(&need))); ok == 0 {
		return nil, fmt.Errorf("EnumProcessModules: %w", err)
	}
	var out []module
	for _, m := range list[:need/8] {
		var name [1024]uint16
		moduleFileName.Call(p.handle, m, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
		out = append(out, module{uint64(m), syscall.UTF16ToString(name[:])})
	}
	return out, nil
}

// calling is the code at p.call: its argument points to a function, four arguments and room for the result.
var calling = []byte{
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

// run calls a function of the program in a thread of its own. The place for its arguments comes from the caller.
func (p *process) run(room, fn uint64, args ...uint64) (uint64, error) {
	b := make([]byte, 48)
	for i, v := range append([]uint64{fn}, args...) {
		le.PutUint64(b[8*i:], v)
	}
	if err := p.write(room, b); err != nil {
		return 0, err
	}
	t, _, err := newThread.Call(p.handle, 0, 0, uintptr(p.call), uintptr(room), 0, 0)
	if t == 0 {
		return 0, fmt.Errorf("CreateRemoteThread: %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(t))
	if r, err := syscall.WaitForSingleObject(syscall.Handle(t), 5000); r != 0 {
		return 0, fmt.Errorf("the call at %#x didn't end: %v", fn, err)
	}
	if b, err = p.read(room+40, 8); err != nil {
		return 0, err
	}
	return le.Uint64(b), nil
}

// stop suspends all threads, and returns where each is and how to let them go on.
func (p *process) stop() (at []uint64, goOn func(), err error) {
	const access = 0x5a
	var held []uintptr
	goOn = func() {
		for _, h := range held {
			resume.Call(h)
			syscall.CloseHandle(syscall.Handle(h))
		}
	}
	var last, next uintptr
	for { // new threads come at the end of this list
		if status, _, _ := threadAfter.Call(p.handle, last, access, 0, 0, uintptr(unsafe.Pointer(&next))); status != 0 {
			break
		}
		if n, _, _ := suspend.Call(next); int32(n) < 0 { // it has ended
			defer syscall.CloseHandle(syscall.Handle(next))
		} else {
			held = append(held, next)
		}
		last = next
	}
	for _, h := range held {
		const control, size, flags, rip = 0x100001, 1232, 48, 248
		room := make([]byte, size+16)
		c := room[-uintptr(unsafe.Pointer(&room[0]))&15:][:size]
		le.PutUint32(c[flags:], control)
		if ok, _, err := getContext.Call(h, uintptr(unsafe.Pointer(&c[0]))); ok == 0 { // this also waits until it has stopped
			return nil, goOn, fmt.Errorf("GetThreadContext: %w", err)
		}
		at = append(at, le.Uint64(c[rip:]))
	}
	return at, goOn, nil
}
