package pause

import (
	"bytes"
	"os"
	"slices"
	"syscall"
)

func (t *tracer) Active(code, frames, ours, main [][2]uint64, held int, stack uint64) (int, bool) {
	mem, err := os.Open(Proc(t.pid, "mem"))
	if err != nil {
		return len(code), true
	}
	defer mem.Close()
	regions, text, all, stacks := maps(t.pid, ours)
	u := &unwinder{mem: mem, regions: regions, tables: map[uint64]span{}, loaded: t.loaded}
	left := budget(largest)
	for _, th := range t.now {
		var r syscall.PtraceRegs
		if th.gone || syscall.PtraceGetRegs(th.tid, &r) != nil {
			continue
		}
		f := registers(&r)
		pc, sp, fp, link := f.pc, f.reg[stackReg]-below, f.reg[frameReg], f.link()
		if n := slices.IndexFunc(code, func(s [2]uint64) bool { return pc >= s[0] && pc < s[1] }); n >= 0 {
			return n, th.tid == held
		}
		if th.tid == held {
			sp, fp, link = stack, stack, 0
		} else if u.throws(pc) {
			return len(code), false
		}
		i := slices.IndexFunc(stacks, func(s span) bool { return sp >= s.from && sp < s.to })
		if i < 0 {
			return len(code), th.tid == held
		}
		end, whole := left.reach(sp, own(th.tid, &r), stacks[i].to)
		b := make([]byte, (end-sp)&^7)
		// A guard page ends the stack, but maps may not show it.
		n, _ := mem.ReadAt(b, int64(sp))
		if n == 0 {
			return len(code), th.tid == held
		}
		w := walker{mem: mem, text: text, code: all, sp: sp, stack: b[:n&^7], cut: !whole && n == len(b)}
		if n := w.active(code, frames, main, fp, link, th.tid == held); n >= 0 {
			return n, th.tid == held
		}
	}
	return -1, false
}

// throws reports whether a thread is in a function that ends a throw.
func (u *unwinder) throws(pc uint64) bool {
	var b [4]byte
	if _, err := u.mem.ReadAt(b[:], int64(pc-4)); err != nil || bytes.HasSuffix(b[:], systemCall) {
		return false // most threads wait
	}
	_, _, err := u.callerAt(&frame{pc: pc, inner: true}, pc)
	return err == errThrows
}

// active is walk for when a mistake is not only a wrong hint. It follows the
// frame pointers as long as they lead from one function that keeps them to the
// next. Elsewhere, any address after a call counts, also an old one that lies
// around. If exact is true, fp is certain to be a frame. The result is len(code)
// if the part of a stack that is cut off would have to tell.
func (w *walker) active(code, frames, main [][2]uint64, fp, link uint64, exact bool) int {
	which := func(v uint64) int {
		// A call at the very end of a function doesn't return.
		n := slices.IndexFunc(code, func(s [2]uint64) bool { return v > s[0] && v < s[1] })
		if n >= 0 && !w.returns(w.text, v) {
			return -1
		}
		return n
	}
	scan := func(i, end int) int {
		for ; i+8 <= end; i += 8 {
			if n := which(w.address(i)); n >= 0 {
				return n
			}
		}
		if w.cut && end == len(w.stack) {
			return len(code)
		}
		return -1
	}
	keeps := func(v uint64) bool {
		n, _ := slices.BinarySearchFunc(frames, v, func(s [2]uint64, v uint64) int {
			if s[0] < v {
				return -1
			}
			return 1
		})
		return n > 0 && v <= frames[n-1][1]
	}
	if n := which(link); n >= 0 {
		return n
	}
	for i, was := 0, uint64(0); ; {
		if !w.frame(fp, i-8) || !w.returns(w.code, w.address(int(fp-w.sp)+8)) {
			return scan(i, len(w.stack))
		}
		at := int(fp - w.sp)
		if !exact {
			if n := scan(i, at); n >= 0 {
				return n
			}
		}
		caller := w.address(at + 8)
		if n := which(caller); n >= 0 {
			return n
		}
		if !in(w.text, caller) && slices.ContainsFunc(main, func(s [2]uint64) bool { return was > s[0] && was <= s[1] }) {
			return -1
		}
		was = caller
		fp, i, exact = w.at(at), at+16, true
		if !keeps(caller) {
			return scan(i, len(w.stack))
		}
	}
}
