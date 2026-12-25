package pause

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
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
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", t.pid))
	if err != nil {
		return err
	}
	defer mem.Close()
	regions := t.regions()
	u := &unwinder{mem: mem, regions: regions, tables: map[uint64]span{}, loaded: t.loaded}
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
		if c := u.inside(registers(&r), code); c != nil {
			if time.Since(since) > time.Second {
				return &InUse{*c}
			}
			return fmt.Errorf("%w: %s is running", errAgain, c.Name)
		}
	}
	return nil
}

func (t *tracer) regions() []region {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", t.pid))
	var out []region
	for l := range strings.Lines(string(b)) {
		var r region
		var perm, dev, ino string
		fmt.Sscanf(l, "%x-%x %s %x %s %s", &r.from, &r.to, &perm, &r.off, &dev, &ino)
		if i := strings.IndexAny(l, "/["); i >= 0 {
			r.path = strings.TrimSpace(l[i:])
		}
		out = append(out, r)
	}
	return out
}

// inside returns the code that a thread is in or returns to. Where the
// unwind tables end, everything on the stack counts that looks like a return
// address.
func (u *unwinder) inside(f frame, code []Code) *Code {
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
		if err != nil || ok && !f.inner && up.reg[stackReg] <= f.reg[stackReg] {
			break
		}
		if !ok {
			return nil
		}
		f = up
	}
	if stackReg == 31 { // arm64
		if n := at(unsigned(f.reg[30]), false); n != nil {
			return n
		}
	}
	from := f.reg[stackReg]
	read := false
	for _, r := range u.regions {
		if from < r.from || from >= r.to {
			continue
		}
		b := make([]byte, 1<<16)
		var err error
		// An error is the end of this stack: a guard page, and then maybe another
		// thread's stack.
		for sp := from; sp < r.to && err == nil; sp += uint64(len(b)) {
			var n int
			n, err = u.mem.ReadAt(b[:min(r.to-sp, uint64(len(b)))], int64(sp))
			read = read || n > 0
			for i := 0; i+8 <= n; i += 8 {
				if n := at(unsigned(binary.LittleEndian.Uint64(b[i:])), false); n != nil {
					return n
				}
			}
		}
	}
	if !read {
		return &Code{Name: "an unknown function"}
	}
	return nil
}
