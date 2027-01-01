package pause

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
)

// returns fails if a thread comes back to where busy says: a call returns there,
// or a signal handler interrupted it there. Any such address on a stack counts.
func (t *tracer) returns(threads []frame, busy Busy) error {
	mem, err := os.Open(Proc(t.pid, "mem"))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer mem.Close()
	regions, _, text, _ := maps(t.pid, nil)
	u := &unwinder{mem: mem, regions: regions, tables: map[uint64]span{}, loaded: t.loaded}
	left := budget(largest)
	var room []byte
	var done []span // stacks in the same memory are read together, from the lowest one
	slices.SortFunc(threads, func(a, b frame) int { return cmp.Compare(a.reg[stackReg], b.reg[stackReg]) })
	for _, f := range threads {
		known := true
		from := []uint64{f.reg[stackReg]}
		for n := 0; n < len(from); n++ {
			sp, i := u.stack(from[n] &^ 7)
			if i < 0 {
				known = false
				continue
			}
			if slices.ContainsFunc(done, func(s span) bool { return sp >= s.from && sp < s.to }) {
				continue
			}
			end, all := left.reach(sp, f.own, u.top(i, f.own))
			room = slices.Grow(room[:0], int(end-sp))
			got, _ := mem.ReadAt(room[:end-sp], int64(sp)) // a guard page can end it earlier
			b := room[:got&^7]
			all = (all || got < int(end-sp)) && len(b) > 0
			for i := 0; i < len(b); i += 8 {
				if busy(binary.LittleEndian.Uint64(b[i:]), sp+uint64(i)) {
					return errStays
				}
				was, low, high, ok := interrupted(b, i, text)
				if !ok {
					continue
				}
				if sp >= low && sp < high && high <= end {
					b, end, all = b[:min(len(b), int(high-sp)&^7)], high, true
				}
				if (was < sp || was >= end) && !slices.Contains(from, was) {
					from = append(from, was)
				}
			}
			if all {
				done = append(done, span{sp, sp + uint64(len(b))})
			}
			if known = known && all; len(from) > 64 {
				return errHidden
			}
		}
		if !known {
			if err := u.leaves(f, busy); err != nil {
				return err
			}
		}
	}
	return nil
}

// stack returns where the memory of a stack begins, at sp or above, and its
// region, or -1. A stack that is full ends in a guard above sp, and the main
// thread's only grows when it's used.
func (u *unwinder) stack(sp uint64) (uint64, int) {
	i := slices.IndexFunc(u.regions, func(r region) bool { return sp < r.to })
	if i >= 0 && sp < u.regions[i].from && u.regions[i].path == "[stack]" {
		return u.regions[i].from, i
	}
	page := uint64(os.Getpagesize())
	for n := 0; i >= 0 && i < len(u.regions) && sp >= u.regions[i].from && n < 2048; n++ {
		r := u.regions[i]
		if r.closed { // which doesn't keep hcc from reading
			sp, i = r.to, i+1
			continue
		}
		if _, err := u.mem.ReadAt(make([]byte, 8), int64(sp)); err == nil {
			return sp, i
		}
		if sp = sp&^(page-1) + page; sp >= r.to {
			i++
		}
	}
	return sp, -1
}

// top returns where the memory of a stack ends that begins in a region. If a
// part of it is locked, for example, the stack is in several regions.
func (u *unwinder) top(i int, own uint64) uint64 {
	end := u.regions[i].to
	for _, r := range u.regions[i+1:] {
		if r.from != end || r.closed {
			break
		}
		if end = r.to; r.path == "[stack]" || own >= r.from && own < r.to {
			return end
		}
	}
	return u.regions[i].to
}

// leaves fails unless the unwind tables lead from f to the thread's first call,
// and not by where busy says.
func (u *unwinder) leaves(f frame, busy Busy) error {
	for range 1 << 16 {
		if busy(f.pc, 0) {
			return errHidden
		}
		up, ok, err := u.caller(&f)
		if err == ErrLong {
			return err // another try would take as long
		} else if err != nil || ok && !f.inner && up.reg[stackReg] <= f.reg[stackReg] {
			return errHidden
		}
		if !ok {
			return nil
		}
		f = up
	}
	return errHidden
}
