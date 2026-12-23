package pause

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"syscall"
)

type span struct{ from, to uint64 }

func (t *tracer) Stacks(pool uint64) (out []uint64, err error) {
	_, err = t.Do(func(uint64) bool { return false }, func() error {
		mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", t.pid))
		if err != nil {
			return err
		}
		defer mem.Close()
		text, stacks := t.maps(pool)
		for _, th := range t.now {
			var r syscall.PtraceRegs
			if th.gone || syscall.PtraceGetRegs(th.tid, &r) != nil {
				continue
			}
			pc, sp, fp := where(&r)
			for _, s := range stacks {
				if sp >= s.from && sp < s.to {
					// A deep stack is cut off: 1 MiB holds thousands of calls.
					b := make([]byte, min(s.to-sp, 1<<20)&^7)
					n, _ := mem.ReadAt(b, int64(sp))
					w := walker{mem: mem, text: text, sp: sp, stack: b[:n&^7]}
					out = append(out, w.walk(pc, fp)...)
				}
			}
		}
		return nil
	})
	return out, err
}

// maps returns the program's own code, and the memory a stack may be in.
func (t *tracer) maps(pool uint64) (text, stacks []span) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", t.pid))
	exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", t.pid))
	for l := range strings.Lines(string(b)) {
		var s span
		var perm, off, dev, ino, path string
		fmt.Sscanf(l, "%x-%x %s %s %s %s %s", &s.from, &s.to, &perm, &off, &dev, &ino, &path)
		switch {
		case len(perm) < 4:
		case perm[2] == 'x' && (path == exe || pool >= s.from && pool < s.to):
			text = append(text, s)
		case perm[:2] == "rw" && (path == "" || path[0] == '['):
			stacks = append(stacks, s)
		}
	}
	return text, stacks
}

type walker struct {
	mem   *os.File
	text  []span
	sp    uint64
	stack []byte
}

func (w *walker) at(i int) uint64 { return binary.LittleEndian.Uint64(w.stack[i:]) }

// frame reports whether a caller's frame can be at v, above the word at i.
func (w *walker) frame(v uint64, i int) bool {
	return v%8 == 0 && v > w.sp+uint64(i) && v+16 <= w.sp+uint64(len(w.stack))
}

// returns reports whether v is the address after a call in the program.
func (w *walker) returns(v uint64) bool {
	for _, s := range w.text {
		if v >= s.from+8 && v < s.to {
			var b [8]byte
			_, err := w.mem.ReadAt(b[:], int64(v-8))
			return err == nil && isCall(b[:])
		}
	}
	return false
}

func (w *walker) inText(v uint64) bool {
	for _, s := range w.text {
		if v >= s.from && v < s.to {
			return true
		}
	}
	return false
}

// walk returns the program's functions on one stack. The program is a debug
// build, so its own functions keep frame pointers. Libraries may not: a
// thread that waits in one is followed from the first return address into
// the program.
func (w *walker) walk(pc, fp uint64) (out []uint64) {
	i := 0
	if w.inText(pc) {
		out = append(out, pc)
	} else {
		for i < len(w.stack) && !w.returns(w.at(i)) {
			i += 8
		}
		if i == len(w.stack) {
			return nil
		}
		out = append(out, w.at(i))
		// The caller's frame pointer: still in the register, or saved by the
		// library below the return address.
		if !w.frame(fp, i) {
			for j := i - 8; j >= 0; j -= 8 {
				if v := w.at(j); w.frame(v, i) && w.returns(w.at(int(v-w.sp)+8)) {
					fp = v
					break
				}
			}
		}
	}
	for w.frame(fp, i) {
		i = int(fp - w.sp)
		out = append(out, w.at(i+8))
		fp = w.at(i)
	}
	return out
}
