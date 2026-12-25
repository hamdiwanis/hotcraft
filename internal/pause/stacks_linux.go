package pause

import (
	"fmt"
	"os"
	"slices"
	"syscall"
)

func (t *tracer) Elsewhere(at []uint64) ([]uint64, error) {
	var threads []span // from the stack pointer to the thread's own data
	_, err := t.Do(func(uint64) bool { return false }, func() error {
		for _, th := range t.now {
			var r syscall.PtraceRegs
			if !th.gone && syscall.PtraceGetRegs(th.tid, &r) == nil {
				_, sp, _, _ := where(&r)
				threads = append(threads, span{sp, own(th.tid, &r)})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", t.pid))
	if err != nil {
		return nil, err
	}
	defer mem.Close()
	// A stack ends at a guard page, which can't be read.
	joined := func(from, to uint64) bool {
		const most = 64 << 20
		if from >= to || to-from > most {
			return from == to
		}
		n, _ := mem.ReadAt(make([]byte, to-from), int64(from))
		return n == int(to-from)
	}
	// The program's thread-locals are right below the thread's own data.
	const locals = 1 << 10
	threads = slices.DeleteFunc(threads, func(th span) bool { return !joined(th.from, th.to) })
	return slices.DeleteFunc(slices.Clone(at), func(a uint64) bool {
		return slices.ContainsFunc(threads, func(th span) bool {
			return a >= th.from && a+locals < th.to || a < th.from && joined(a, th.from)
		})
	}), nil
}
