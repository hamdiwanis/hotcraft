package pause

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
)

var errStacks = errors.New("the stacks of the program's threads can't be read")

func (t *tracer) Threads() (out []Thread, err error) {
	_, err = t.Do(func(uint64) bool { return false }, func() error {
		var threads []frame
		for _, th := range t.now {
			var r syscall.PtraceRegs
			if !th.gone && syscall.PtraceGetRegs(th.tid, &r) == nil {
				f := registers(&r)
				f.own = own(th.tid, &r)
				threads = append(threads, f)
			}
		}
		out, err = copyThreads(t.pid, threads)
		return err
	})
	return out, err
}

// CopyThreads copies the registers and stacks of threads that something else
// has stopped. For regs, see Copy.
func CopyThreads(pid int, regs []uint64) ([]Thread, error) { return copyThreads(pid, listed(regs)) }

func copyThreads(pid int, threads []frame) (out []Thread, err error) {
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", pid))
	if err != nil {
		return nil, errStacks
	}
	defer mem.Close()
	all, _, _, stacks := maps(pid, nil)
	add := func(th Thread, to uint64) error {
		const most = 64 << 20
		th.From &^= 7
		if to-th.From > most {
			return errStacks
		}
		th.Stack = make([]byte, to-th.From)
		n, _ := mem.ReadAt(th.Stack, int64(th.From)) // a guard page can end it earlier
		th.Stack = th.Stack[:n&^7]
		out = append(out, th)
		if n < 8 {
			return errStacks
		}
		return nil
	}
	used := map[span]bool{}
	for _, f := range threads {
		sp := f.reg[stackReg]
		i := slices.IndexFunc(stacks, func(s span) bool { return sp >= s.from && sp < s.to })
		if i < 0 {
			return nil, errStacks
		}
		const redZone = 128 // of x86-64: a function may use it below the stack pointer
		s := stacks[i]
		used[s] = true
		v := Thread{PC: f.pc, SP: sp, FP: f.reg[frameReg], Link: f.link(), Regs: f.reg[:], From: max(sp-redZone, s.from)}
		v.Low = v.From
		if f.own > sp && f.own < s.to { // at the top of the thread's stack
			s.to, v.Low = f.own, s.from
		}
		if err := add(v, s.to); err != nil {
			return nil, err
		}
	}
	for _, r := range all {
		if r.path == "[stack]" && !used[r.span] && !MainEnded(pid) {
			if err := add(Thread{Low: r.from, From: r.from}, r.to); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
