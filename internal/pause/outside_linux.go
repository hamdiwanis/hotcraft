package pause

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"time"
)

func (t *tracer) Learn(f []Frame) {
	done := make(chan struct{})
	t.calls <- func() {
		t.loaded = append(t.loaded, f...)
		close(done)
	}
	<-done
}

func (t *tracer) Outside(code []Code, since time.Time) error {
	mem, err := os.Open(Proc(t.pid, "mem"))
	if err != nil {
		return err
	}
	defer mem.Close()
	regions, _, _, _ := maps(t.pid, nil)
	u := &unwinder{mem: mem, regions: regions, tables: map[uint64]span{}, loaded: t.loaded}
	left := budget(largest)
	for _, th := range t.now {
		var r syscall.PtraceRegs
		if th.gone {
			continue
		}
		if err := syscall.PtraceGetRegs(th.tid, &r); err != nil {
			if err == syscall.ESRCH {
				continue
			}
			return err
		}
		f := registers(&r)
		f.own = own(th.tid, &r)
		if c := u.inside(f, code, &left); c != nil {
			if time.Since(since) > time.Second {
				return &InUse{*c}
			}
			return fmt.Errorf("%w: %s is running", errAgain, c.Name)
		}
	}
	return nil
}

// inside returns the code that a thread is in or returns to. Where the
// unwind tables end, everything on the stack counts that looks like a return
// address.
func (u *unwinder) inside(f frame, code []Code, left *budget) *Code {
	top := f.own
	at := func(pc uint64, inner bool) *Code {
		for i, c := range code {
			if pc >= c.From && (pc < c.To || pc == c.To && !inner) {
				return &code[i]
			}
		}
		return nil
	}
	for range 1 << 16 {
		if n := at(f.pc, f.inner); n != nil {
			return n
		}
		up, ok, err := u.caller(&f)
		if err == errThrows { // where it jumps to may only be in a register
			for _, v := range f.reg {
				if n := at(v&addressBits, false); n != nil {
					return n
				}
			}
		}
		if err != nil || ok && !f.inner && up.reg[stackReg] <= f.reg[stackReg] {
			break
		}
		if !ok {
			return nil
		}
		f = up
	}
	if stackReg == 31 { // arm64
		if n := at(f.reg[30]&addressBits, false); n != nil {
			return n
		}
	}
	sp, i := u.stack(f.reg[stackReg])
	if i < 0 {
		return &Code{Name: "an unknown function"}
	}
	end, all := left.reach(sp, top, u.top(i, top))
	b := make([]byte, 1<<16)
	// An error is the end of this stack: a guard page, and then maybe another
	// thread's stack.
	var err error
	for ; sp < end && err == nil; sp += uint64(len(b)) {
		var n int
		n, err = u.mem.ReadAt(b[:min(end-sp, uint64(len(b)))], int64(sp))
		for i := 0; i+8 <= n; i += 8 {
			if n := at(binary.LittleEndian.Uint64(b[i:])&addressBits, false); n != nil {
				return n
			}
		}
	}
	if !all && err == nil {
		return &Code{Name: "an unknown function"}
	}
	return nil
}
