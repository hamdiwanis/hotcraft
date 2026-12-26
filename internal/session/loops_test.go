package session

import (
	"slices"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/move"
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
		reached     bool
	}{
		{"not there", pause.Stack{At: []uint64{caller}}, 0, false, true, false},
		{"not there, as far as can be seen", pause.Stack{At: []uint64{caller}, Cut: true}, 0, false, false, false},
		{"maybe there", pause.Stack{Cut: true, Maybe: []uint64{loop}}, 0, false, false, false},
		{"called", pause.Stack{At: []uint64{loop, caller}}, 1, false, false, false},
		{"called by itself", pause.Stack{At: []uint64{loop, loop, caller}}, 1, false, false, false},
		{"what the thread is for", pause.Stack{At: []uint64{loop}}, 1, true, false, false},
		{"started by the library", pause.Stack{At: []uint64{loop, library}}, 1, true, false, false},
		{"its caller isn't known", pause.Stack{At: []uint64{loop}, Cut: true}, 1, false, false, false},
		{"not there yet", pause.Stack{At: []uint64{caller}}, 0, false, false, true},
	} {
		o := &old{body: &body{span: span{0x100, 0x200}}}
		o.find([]pause.Stack{c.stack}, standard, c.reached)
		if len(o.threads) != c.in || o.first != c.first || o.done != c.done {
			t.Errorf("%s: %d threads, first %v, done %v", c.name, len(o.threads), o.first, o.done)
		}
	}
}

// A later save may not move the copy that a call will get to.
func TestEnd(t *testing.T) {
	at := func(n uint64, code string) *body { return &body{span: span{n << 8, n<<8 + 0x80}, code: code} }
	f := &replaced{live: at(4, "new")}
	for n := uint64(1); n < 4; n++ {
		f.old = append(f.old, &old{body: at(n, "old")})
	}
	f.old[0].way, f.old[1].way = &way{to: f.old[1].body}, &way{to: f.old[2].body}
	reached := map[*body]bool{}
	f.reach([]pause.Stack{{At: []uint64{0x210}}}, reached)
	if reached[f.old[1].body] || !reached[f.old[2].body] {
		t.Errorf("the call in the second copy gets to %v", reached)
	}
	if end := f.end(f.old[0]); end != f.old[2] {
		t.Errorf("it ends in %#x", end.from)
	}
	f.old[2].way = &way{to: f.live}
	if end := f.end(f.old[0]); end.body != f.live {
		t.Errorf("it ends in %#x, not in the live code", end.from)
	}
}

// hcc would keep an object file for each save.
func TestFinish(t *testing.T) {
	at := func(n uint64) *body {
		v := &body{span: span{n << 8, n<<8 + 0x80}, at: n << 8, code: "old"}
		v.run = func() (*move.Func, error) { return &move.Func{}, nil }
		v.like, v.loose = v.run, func() (loose, error) { return loose{}, nil }
		return v
	}
	for _, c := range []struct {
		name   string
		stacks []pause.Stack
		change func(f *replaced)
		gone   []uint64
	}{
		{"all calls have ended", []pause.Stack{{At: []uint64{0x910}}}, nil, []uint64{2, 3, 4}},
		{"one runs", []pause.Stack{{At: []uint64{0x910, 0x310}}}, nil, []uint64{2, 4}},
		{"one may run", []pause.Stack{{At: []uint64{0x910}, Cut: true, Maybe: []uint64{0x310}}}, nil, nil},
		{"the callers aren't known", []pause.Stack{{Cut: true}}, nil, nil},
		{"they weren't found three times", []pause.Stack{{Cut: true}}, func(f *replaced) { f.old[2].missed = enough }, []uint64{3}},
		{"a call goes from one to the other", []pause.Stack{{At: []uint64{0x210}}}, func(f *replaced) {
			f.old[1].way = &way{to: f.old[3].body}
		}, []uint64{3}},
		{"it is between them", []pause.Stack{{At: []uint64{0x710}}}, func(f *replaced) {
			f.old[1].way = &way{to: f.old[3].body, jumps: []span{{0x700, 0x780}, {0x800, 0x805}}, taken: true}
		}, []uint64{3}},
		{"it is at the first jump between them", []pause.Stack{{At: []uint64{0x801}}}, func(f *replaced) {
			f.old[1].way = &way{to: f.old[3].body, jumps: []span{{0x700, 0x780}, {0x800, 0x805}}, taken: true}
		}, []uint64{3}},
		{"it has gone there", []pause.Stack{{At: []uint64{0x910}}}, func(f *replaced) {
			f.old[1].way = &way{to: f.old[3].body, taken: true}
		}, []uint64{2, 3, 4}},
		{"replaced just now", nil, func(f *replaced) { f.old[1].since = time.Now() }, []uint64{3, 4}},
	} {
		f := &replaced{at: 0x100, live: at(5)}
		f.live.code = "new"
		for n := range uint64(4) {
			f.old = append(f.old, &old{body: at(n + 1), since: time.Now().Add(-2 * soon)})
		}
		if c.change != nil {
			c.change(f)
		}
		s := &Session{replaced: map[uint64]*replaced{f.at: f}}
		s.finish(c.stacks)
		var gone []uint64
		for i, o := range f.old {
			if _, err := o.run(); (err != nil) != o.gone || o.gone && !o.done {
				t.Errorf("%s: copy %d is gone: %v, done: %v, and %v", c.name, i+1, o.gone, o.done, err)
			}
			if o.gone {
				gone = append(gone, uint64(i)+1)
			}
		}
		if !slices.Equal(gone, c.gone) {
			t.Errorf("%s: %v are gone, want %v", c.name, gone, c.gone)
		}
		if slices.ContainsFunc(f.stuck(nil, false), func(o *old) bool { return o.gone }) {
			t.Errorf("%s: one that is gone may still run", c.name)
		}
	}
}
