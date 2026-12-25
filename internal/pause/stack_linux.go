package pause

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
)

type span struct{ from, to uint64 }

func (t *tracer) Stacks(own [][2]uint64) (out []uint64, err error) {
	_, err = t.Do(func(uint64) bool { return false }, func() error {
		mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", t.pid))
		if err != nil {
			return err
		}
		defer mem.Close()
		text, code, stacks := t.maps(own)
		for _, th := range t.now {
			var r syscall.PtraceRegs
			if th.gone || syscall.PtraceGetRegs(th.tid, &r) != nil {
				continue
			}
			pc, sp, fp, link := where(&r)
			sp -= below
			for _, s := range stacks {
				if sp >= s.from && sp < s.to {
					// A deep stack is cut off: 1 MiB holds thousands of calls.
					b := make([]byte, min(s.to-sp, 1<<20)&^7)
					n, _ := mem.ReadAt(b, int64(sp))
					w := walker{mem: mem, text: text, code: code, sp: sp, stack: b[:n&^7]}
					out = append(out, w.walk(pc, fp, link)...)
				}
			}
		}
		return nil
	})
	return out, err
}

// maps returns the program's own code, all code with its libraries', and the
// memory a stack may be in.
func (t *tracer) maps(own [][2]uint64) (text, code, stacks []span) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", t.pid))
	exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", t.pid))
	for l := range strings.Lines(string(b)) {
		var s span
		var perm, off, dev, ino, path string
		fmt.Sscanf(l, "%x-%x %s %s %s %s %s", &s.from, &s.to, &perm, &off, &dev, &ino, &path)
		switch {
		case len(perm) < 4:
		case perm[2] == 'x':
			code = append(code, s)
			if path == exe || slices.ContainsFunc(own, func(o [2]uint64) bool { return o[0] < s.to && s.from < o[1] }) {
				text = append(text, s)
			}
		case perm[:2] == "rw" && (path == "" || path[0] == '['):
			stacks = append(stacks, s)
		}
	}
	return text, code, stacks
}

type walker struct {
	mem   io.ReaderAt
	text  []span // the program's code
	code  []span // and its libraries'
	sp    uint64
	stack []byte
}

func (w *walker) at(i int) uint64 { return binary.LittleEndian.Uint64(w.stack[i:]) }

func (w *walker) address(i int) uint64 { return unsigned(w.at(i)) }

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

// walk returns where a thread is: pc, and the addresses it will return to.
func (w *walker) walk(pc, fp, link uint64) []uint64 {
	out := w.frames(pc, fp)
	if w.returns(w.text, link) {
		out = append(out, link) // arm64: a function that calls nothing has no frame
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
