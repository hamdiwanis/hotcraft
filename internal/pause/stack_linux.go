package pause

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

type span struct{ from, to uint64 }

func (t *tracer) Stacks(code [][2]uint64) (out []Stack, err error) {
	var walk func() []Stack
	_, err = t.Do(func(uint64) bool { return false }, func() error {
		var threads []frame
		for _, th := range t.now {
			var r syscall.PtraceRegs
			if !th.gone && syscall.PtraceGetRegs(th.tid, &r) == nil {
				f := registers(&r)
				f.thread, f.own = uint64(th.tid), own(th.tid, &r)
				threads = append(threads, f)
			}
		}
		walk, err = copyStacks(t.pid, code, t.loaded, threads)
		return err
	})
	if err != nil {
		return nil, err
	}
	return walk(), nil
}

// Copy copies the stacks of threads that something else has stopped. The
// result finds out where they were, and can do so when they run again. For each
// thread, regs has what expose in agent.c lists.
func Copy(pid int, own [][2]uint64, loaded []Frame, regs []uint64) (func() []Stack, error) {
	return copyStacks(pid, own, loaded, listed(regs))
}

func listed(regs []uint64) (out []frame) {
	for ; len(regs) > registerCount+1; regs = regs[2+registerCount:] {
		f := frame{thread: regs[0], pc: regs[registerCount], own: regs[1+registerCount], inner: true}
		copy(f.reg[:], regs[1:1+registerCount])
		out = append(out, f)
	}
	return out
}

func copyStacks(pid int, own [][2]uint64, loaded []Frame, threads []frame) (func() []Stack, error) {
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", pid))
	if err != nil {
		return nil, err
	}
	regions, text, code, stacks := maps(pid, own)
	var all []*walker
	for _, f := range threads {
		w := &walker{start: f, text: text, code: code, sp: f.reg[stackReg] - below}
		for _, s := range stacks {
			if w.sp >= s.from && w.sp < s.to {
				// A deep stack is cut off: 1 MiB holds thousands of calls.
				b := make([]byte, min(s.to-w.sp, 1<<20)&^7)
				n, _ := mem.ReadAt(b, int64(w.sp))
				w.stack = b[:n&^7]
			}
		}
		all = append(all, w)
	}
	return func() (out []Stack) {
		defer mem.Close()
		tables := map[uint64]span{}
		for _, w := range all {
			w.mem = &then{mem, w.sp, w.stack} // code doesn't change
			s := w.unwind(&unwinder{mem: w.mem, regions: regions, tables: tables, loaded: loaded})
			s.PID, s.Own = pid, w.start.own
			s.Maybe = slices.DeleteFunc(s.Maybe, func(pc uint64) bool { return !in(text, pc) })
			out = append(out, s)
		}
		return out
	}, nil
}

// then is a process whose stack was copied earlier.
type then struct {
	mem   io.ReaderAt
	sp    uint64
	stack []byte
}

func (t *then) ReadAt(b []byte, at int64) (int, error) {
	if i := uint64(at) - t.sp; uint64(at) >= t.sp && i+uint64(len(b)) <= uint64(len(t.stack)) {
		return copy(b, t.stack[i:]), nil
	}
	return t.mem.ReadAt(b, at)
}

// maps returns what is mapped, the program's own code, all code with its
// libraries', and the memory a stack may be in.
func maps(pid int, own [][2]uint64) (all []region, text, code, stacks []span) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", pid))
	exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	for l := range strings.Lines(string(b)) {
		var r region
		var perm, dev, ino string
		fmt.Sscanf(l, "%x-%x %s %x %s %s", &r.from, &r.to, &perm, &r.off, &dev, &ino)
		if i := strings.IndexAny(l, "/["); i >= 0 {
			r.path = strings.TrimSpace(l[i:])
		}
		r.closed = strings.HasPrefix(perm, "---")
		all = append(all, r)
		switch {
		case len(perm) < 4:
		case perm[2] == 'x':
			code = append(code, r.span)
			if r.path == exe || slices.ContainsFunc(own, func(o [2]uint64) bool { return o[0] < r.to && r.from < o[1] }) {
				text = append(text, r.span)
			}
		case perm[:2] == "rw" && (r.path == "" || r.path[0] == '['):
			stacks = append(stacks, r.span)
		}
	}
	return all, text, code, stacks
}

type walker struct {
	start frame
	mem   io.ReaderAt
	text  []span // the program's code
	code  []span // and its libraries'
	sp    uint64
	stack []byte
}

func (w *walker) at(i int) uint64 { return binary.LittleEndian.Uint64(w.stack[i:]) }

func (w *walker) address(i int) uint64 { return w.at(i) & addressBits }

// frame reports whether a caller's frame can be at v, above the word at i.
func (w *walker) frame(v uint64, i int) bool {
	return v%8 == 0 && v > w.sp+uint64(i) && v+16 <= w.sp+uint64(len(w.stack))
}

func in(spans []span, v uint64) bool {
	return slices.ContainsFunc(spans, func(s span) bool { return v >= s.from && v < s.to })
}

// returns reports whether v is the address after a call in one of the spans.
func (w *walker) returns(spans []span, v uint64) bool {
	var b [8]byte
	if v < 8 || !in(spans, v) || !in(spans, v-8) {
		return false
	}
	_, err := w.mem.ReadAt(b[:], int64(v-8))
	return err == nil && isCall(b[:])
}

// chain follows the frame pointers from the frame at fp. The frame's own
// return address must follow a call, or fp isn't a frame pointer.
func (w *walker) chain(fp uint64, i int) (out []uint64) {
	for w.frame(fp, i) {
		i = int(fp - w.sp)
		if v := w.address(i + 8); len(out) > 0 || w.returns(w.code, v) {
			out = append(out, v)
			fp = w.at(i)
			continue
		}
		return nil
	}
	return out
}

// unwind finds the calls that a thread is in. After code without an unwind
// table, such as a compiler's output in memory, it has to guess.
func (w *walker) unwind(u *unwinder) Stack {
	s := Stack{Thread: w.start.thread}
	calls := 0
	for f := w.start; calls < 1<<16; calls++ {
		up, ok, err := u.caller(&f)
		if err != nil && in(w.text, f.pc) {
			if w.returns(w.text, f.link()) {
				s.Maybe = append(s.Maybe, f.link())
			}
			up, ok, err = w.above(&f)
			s.Cut = s.Cut || f.inner // it may not have a frame yet
		}
		if err != nil {
			rest := *w
			if sp := f.reg[stackReg]; sp > w.sp && sp-w.sp <= uint64(len(w.stack)) {
				rest.sp, rest.stack = sp, w.stack[sp-w.sp:]
			}
			s.Cut, s.Maybe = true, append(s.Maybe, rest.walk(f.pc, f.reg[frameReg], f.link())...)
			break
		}
		if in(w.text, f.pc) {
			s.At, s.SP = append(s.At, f.pc), append(s.SP, f.reg[stackReg])
		}
		if !ok || !f.inner && up.reg[stackReg] <= f.reg[stackReg] {
			break
		}
		f = up
	}
	return s
}

// above returns the caller of a function of the program that has no table: in
// a debug build, they keep frame pointers.
func (w *walker) above(f *frame) (up frame, ok bool, err error) {
	at := f.reg[frameReg]
	if at < w.sp || !w.frame(at, -8) {
		return up, false, nil
	}
	i := int(at - w.sp)
	up = frame{pc: w.address(i + 8), reg: f.reg}
	up.reg[frameReg], up.reg[stackReg] = w.at(i), at+16
	return up, true, nil
}

// walk works without unwind tables. It returns where a thread is: pc, and the
// addresses it will return to.
func (w *walker) walk(pc, fp, link uint64) []uint64 {
	out := w.frames(pc, fp)
	if w.returns(w.text, link) {
		out = append(out, link)
	}
	return out
}

// frames returns the return addresses on one stack, and pc. The program is a
// debug build, so its own functions keep frame pointers. Libraries may or may
// not. Old return addresses lie around in memory that isn't used yet, so an
// address alone doesn't prove a call.
func (w *walker) frames(pc, fp uint64) []uint64 {
	if in(w.text, pc) {
		out := []uint64{pc}
		for i := -8; w.frame(fp, i); fp = w.at(i) {
			i = int(fp - w.sp)
			out = append(out, w.address(i+8))
		}
		return out
	}
	inText := func(v uint64) bool { return in(w.text, v) }
	if out := w.chain(fp, -8); out != nil {
		if !inText(out[0]) && slices.ContainsFunc(out, inText) {
			return out // the library keeps frame pointers too
		}
		// fp is the frame of the function that called the library. Its own
		// address is further down, where the library returns to.
		for i := 0; i < int(fp-w.sp); i += 8 {
			if v := w.address(i); w.returns(w.text, v) {
				return append(out, v)
			}
		}
		return out
	}
	// The library uses the register for something else, and saved the caller's
	// frame pointer below the return address.
	var first []uint64
	for i := 0; i < len(w.stack); i += 8 {
		v := w.address(i)
		if !w.returns(w.text, v) {
			continue
		}
		for j := i - 8; j >= 0; j -= 8 {
			if out := w.chain(w.at(j), i); out != nil {
				return append(out, v)
			}
		}
		if first == nil {
			first = []uint64{v}
		}
	}
	return first
}

// Ran returns the CPU time a thread has used. If it stays the same, the thread
// waits for something.
func Ran(pid int, thread uint64) (ns uint64) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/schedstat", pid, thread))
	fmt.Sscan(string(b), &ns)
	return ns
}

// MainEnded reports whether the main thread of a process is over. The others
// may go on.
func MainEnded(pid int) bool { return ended(pid, pid) }

type deep struct{ *tracer }

func (t *tracer) Deep() Pauser { return deep{t} }

func (d deep) Do(busy func(pc uint64) bool, f func() error) (time.Duration, error) {
	return d.tracer.Do(busy, func() error {
		if in, err := d.interrupted(busy); err != nil {
			return err
		} else if in {
			return fmt.Errorf("%w: a signal handler stayed on top of code being replaced", errAgain)
		}
		return f()
	})
}

// interrupted looks for the place where a signal handler returns to. The
// kernel leaves it on the stack that the handler uses.
func (t *tracer) interrupted(busy func(pc uint64) bool) (bool, error) {
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", t.pid))
	if err != nil {
		return false, err
	}
	defer mem.Close()
	_, _, _, stacks := maps(t.pid, nil)
	for _, th := range t.now {
		var r syscall.PtraceRegs
		if th.gone || syscall.PtraceGetRegs(th.tid, &r) != nil {
			continue
		}
		sp := registers(&r).reg[stackReg]
		for _, s := range stacks {
			if sp < s.from || sp >= s.to {
				continue
			}
			b := make([]byte, 1<<20)
			for at := sp &^ 7; at < s.to; at += uint64(len(b)) {
				b = b[:min(uint64(len(b)), s.to-at)]
				n, err := mem.ReadAt(b, int64(at))
				if n == 0 && at == sp&^7 {
					return false, err
				}
				for i := 0; i+8 <= n; i += 8 {
					if busy(binary.LittleEndian.Uint64(b[i:])) {
						return true, nil
					}
				}
				if err != nil {
					break // a guard page ends the stack, but maps may not show it
				}
			}
		}
	}
	return false, nil
}
