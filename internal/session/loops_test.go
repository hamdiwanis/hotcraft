package session

import (
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestFind(t *testing.T) {
	const loop, library, caller = 0x150, 0x250, 0x350
	standard := func(pc uint64) bool { return pc == library }
	for _, c := range []struct {
		name        string
		stack       pause.Stack
		in          int
		first, done bool
	}{
		{"not there", pause.Stack{At: []uint64{caller}}, 0, false, true},
		{"not there, as far as can be seen", pause.Stack{At: []uint64{caller}, Cut: true}, 0, false, false},
		{"maybe there", pause.Stack{Cut: true, Maybe: []uint64{loop}}, 0, false, false},
		{"called", pause.Stack{At: []uint64{loop, caller}}, 1, false, false},
		{"called by itself", pause.Stack{At: []uint64{loop, loop, caller}}, 1, false, false},
		{"what the thread is for", pause.Stack{At: []uint64{loop}}, 1, true, false},
		{"started by the library", pause.Stack{At: []uint64{loop, library}}, 1, true, false},
		{"its caller isn't known", pause.Stack{At: []uint64{loop}, Cut: true}, 1, false, false},
	} {
		o := &old{body: &body{span: span{0x100, 0x200}}}
		o.find([]pause.Stack{c.stack}, standard)
		if len(o.threads) != c.in || o.first != c.first || o.done != c.done {
			t.Errorf("%s: %d threads, first %v, done %v", c.name, len(o.threads), o.first, o.done)
		}
	}
}
