package code

import (
	"maps"
	"slices"
)

// Use is a place where a function refers to a variable.
type Use struct {
	At      int  // in the instruction that does
	Pointer bool // that loads the variable's address
	Passes  bool // the function's result may be an address
	Linked  func(from, to int) bool
}

// OnlyReads reports whether a function does nothing with the variable there but
// to read it. It reports false where it can't tell.
func OnlyReads(arch string, b []byte, u Use) bool {
	w := walk{u, b, arch, x86, map[int][]held{}}
	if arch == "arm64" {
		w.decode = arm64
	}
	for at := 0; at < len(b); {
		in, err := w.decode(b[at:])
		end := at + in.size
		switch {
		case err != nil || in.size == 0:
			return false
		case end <= u.At:
			at = end
			continue
		case in.flow != next || in.mem == store:
			return false
		case u.Pointer:
			return in.mem == load && !in.some && in.n == 8 && len(in.regs) == 1 && in.regs[0] < Vec && w.from(end, held{in.regs[0]: false})
		case in.mem == load:
			return true
		}
		return len(in.writes) == 1 && in.writes[0] < Vec && w.from(end, held{in.writes[0]: false})
	}
	return false
}

// held are the registers with the address, or with one near it. Those that
// something was read through are true.
type held map[int]bool

func (h held) reach(r int) {
	if _, ok := h[r]; ok {
		h[r] = true
	}
}

type walk struct {
	Use
	code   []byte
	arch   string
	decode func([]byte) (insn, error)
	seen   map[int][]held
}

func (w *walk) from(at int, h held) bool {
	for len(h) > 0 {
		if at < 0 || at >= len(w.code) || len(w.seen[at]) > 8 {
			return false
		} else if slices.ContainsFunc(w.seen[at], func(o held) bool { return maps.Equal(o, h) }) {
			return true
		}
		w.seen[at] = append(w.seen[at], maps.Clone(h))
		in, err := w.decode(w.code[at:])
		if err != nil || !w.step(in, h) {
			return false
		}
		end := at + in.size
		switch {
		case in.flow == call:
			w.calls(h)
		case in.flow == next, w.arch == "amd64" && w.code[at] == 0xc9: // leave
		case in.ret:
			_, first := h[0]
			return !w.Passes || !first
		case in.jump == 0:
			return w.traps(at)
		case w.Linked(at, end):
			return false
		default:
			if in.cond && !w.from(end, maps.Clone(h)) {
				return false
			}
			end = at + int(in.jump)
		}
		at = end
	}
	return true
}

// step follows an instruction. It reports false if that does something else with the address.
func (w *walk) step(in insn, h held) bool {
	has := func(r int) bool { _, ok := h[r]; return ok }
	base := in.mem != none && in.base >= 0 && has(in.base)
	reads := slices.ContainsFunc(in.reads, has)
	gets := false
	switch {
	case in.mem == store && (base || reads || slices.ContainsFunc(in.regs, has)):
		return false
	case in.mem == load:
		h.reach(in.base)
		others := slices.Clone(in.reads)
		if i := slices.Index(others, in.at-1); in.some && i >= 0 {
			others = slices.Delete(others, i, i+1)
			h.reach(in.at - 1)
		}
		gets = slices.ContainsFunc(others, has)
	case in.mem == address:
		gets = base || reads
	default:
		gets = reads
	}
	if in.flow == call {
		for r := range h {
			if w.passed(r) && !(r == 8 && w.arch == "arm64" && h[r]) { // where a large result goes, or left over
				return false
			}
		}
		return !reads
	} else if in.flow == jump && !in.cond && reads {
		return false
	}
	copied := in.to != noReg && has(in.from)
	for _, r := range slices.Concat(in.writes, in.regs, []int{in.to}) {
		if delete(h, r); gets && r >= Vec {
			return false
		} else if gets && slices.Contains(in.writes, r) {
			h[r] = false
		}
	}
	if copied {
		if in.to >= Vec || in.n != 8 || in.half > 0 {
			return false
		}
		h[in.to] = false
	}
	return true
}

// passed reports whether a register can hold an argument.
func (w *walk) passed(r int) bool {
	if w.arch == "arm64" {
		return r <= 8
	}
	return slices.Contains([]int{1, 2, 6, 7, 8, 9}, r)
}

// calls forgets what a function doesn't keep.
func (w *walk) calls(h held) {
	kept := []int{3, 12, 13, 14, 15}
	if w.arch == "arm64" {
		kept = []int{19, 20, 21, 22, 23, 24, 25, 26, 27, 28}
	}
	maps.DeleteFunc(h, func(r int, _ bool) bool { return !slices.Contains(kept, r) })
}

// traps reports whether the program ends at an instruction that goes nowhere.
func (w *walk) traps(at int) bool {
	b := w.code[at:]
	if w.arch == "arm64" {
		return b[3] == 0xd4
	}
	return b[0] == 0xcc || b[0] == 0xf4 || len(b) > 1 && b[0] == 0x0f && b[1] == 0x0b
}
