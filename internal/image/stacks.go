package image

import (
	"slices"
	"strings"
)

// The usual ways to run code on a stack of the program's own: those of the C
// library, of Boost, and of small libraries for coroutines.
var switches = []string{"makecontext", "swapcontext", "make_fcontext", "jump_fcontext", "ontop_fcontext", "acosw", "co_switch", "_mco_switch", "coro_transfer"}

// OwnStacks returns a function with which the program switches stacks, or "".
// What is on the ones that don't run is unknown.
func (im *Image) OwnStacks() string { return im.stacks }

func (im *Image) named(symbol string) {
	n, _, _ := strings.Cut(symbol, "@")
	if im.Machine == 0 {
		n = strings.TrimPrefix(n, "_")
	}
	if slices.Contains(switches, n) {
		im.stacks = n
	}
	im.Loads = im.Loads || slices.Contains([]string{"dlopen", "dlmopen", "dlsym", "dlvsym"}, n)
}
