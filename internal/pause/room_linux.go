package pause

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
)

// guardGap is how close Linux lets the main thread's stack get to something
// else.
const guardGap = 1 << 20

// Room returns how many bytes there are below sp until a thread's stack ends.
// own is where the thread keeps its own data, others is where other threads do.
// The result is 0 if sp may be in a stack that the program made by itself:
// nothing shows where that ends.
func Room(pid int, sp, own uint64, others []uint64) uint64 {
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", pid))
	if err != nil {
		return 0
	}
	defer mem.Close()
	regions, _, _, _ := maps(pid, nil)
	i := slices.IndexFunc(regions, func(r region) bool { return sp >= r.from && sp < r.to })
	if i < 0 {
		return 0
	}
	if r := regions[i]; r.path == "[stack]" {
		low := r.to - min(mostStack(pid), r.to)
		if i > 0 {
			low = max(low, regions[i-1].to+guardGap)
		}
		return sp - min(low, sp)
	} else if r.path != "" && !strings.HasPrefix(r.path, "[anon") {
		return 0
	}
	// The C library puts a thread's data above its stack, and a guard below. The
	// guard may only show when it's read.
	page := uint64(os.Getpagesize())
	there := func(at uint64) bool {
		_, err := mem.ReadAt(make([]byte, 1), int64(at))
		return err == nil
	}
	at := sp &^ (page - 1)
	if own < sp || own >= regions[i].to {
		return 0
	}
	for up := at; up <= own; up += page {
		if !there(up) {
			return 0
		}
	}
	guard := i > 0 && regions[i-1].to == regions[i].from && regions[i-1].closed
	for ; at > regions[i].from; at -= page {
		if !there(at - page) {
			guard = true
			break
		}
	}
	if !guard || slices.ContainsFunc(others, func(o uint64) bool { return o >= at && o < sp }) { // or it's another thread's
		return 0
	}
	return sp - at
}

// mostStack returns how large the main thread's stack can get.
func mostStack(pid int) uint64 {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/limits", pid))
	for l := range strings.Lines(string(b)) {
		if rest, ok := strings.CutPrefix(l, "Max stack size"); ok {
			var n uint64
			if _, err := fmt.Sscan(rest, &n); err == nil {
				return n
			}
			return math.MaxUint64 // "unlimited"
		}
	}
	return 0
}
