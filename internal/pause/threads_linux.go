package pause

import (
	"errors"
	"os"
	"slices"
	"syscall"
)

var errStacks = errors.New("the stacks of the program's threads can't be read")

func (t *tracer) Threads() (out []Thread, err error) {
	_, err = t.Do(nil, func() error {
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

// Kept lists what the unwind tables tell about a thread's calls, by Call.To. all
// means that they lead to where the thread started, without a guess.
func (t *Thread) Kept(pid int, loaded []Frame) (kept map[uint64]Kept, all bool) {
	mem, err := os.Open(Proc(pid, "mem"))
	if err != nil {
		return nil, false
	}
	defer mem.Close()
	regions, _, _, _ := maps(pid, nil)
	u := &unwinder{mem: &then{mem, t.From, t.Stack}, regions: regions, tables: map[uint64]span{}, loaded: loaded}
	f := frame{pc: t.PC, inner: true}
	copy(f.reg[:], t.Regs)
	kept, all = map[uint64]Kept{}, true
	for first := true; ; first = false {
		up, ok, err := u.caller(&f)
		if err != nil || up.reg[stackReg] < f.reg[stackReg] || ok && !f.inner && up.reg[stackReg] == f.reg[stackReg] {
			return kept, false
		}
		if f.inner {
			all = all && first // or a signal came there
		} else if _, _, err := u.callerAt(&f, f.pc-1); err != nil {
			all = false
		}
		k := Kept{PC: f.pc & addressBits, FP: f.reg[frameReg]}
		if !f.inner {
			k.SP = f.reg[stackReg]
		}
		for _, s := range up.saved {
			k.Values, k.Slots = append(k.Values, f.reg[s.reg]&untagged), append(k.Slots, s.at)
		}
		if up.reg[stackReg] > f.reg[stackReg] { // or it has nothing on the stack
			kept[up.reg[stackReg]] = k
		}
		if !ok {
			return kept, all && up.back == undefined
		}
		f = up
	}
}

func copyThreads(pid int, threads []frame) (out []Thread, err error) {
	mem, err := os.Open(Proc(pid, "mem"))
	if err != nil {
		return nil, errStacks
	}
	defer mem.Close()
	all, _, _, stacks := maps(pid, nil)
	add := func(th Thread, to uint64) error {
		th.From &^= 7
		if to-th.From > largest {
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
