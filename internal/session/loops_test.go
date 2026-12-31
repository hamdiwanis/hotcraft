package session

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/move"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestFind(t *testing.T) {
	const loop, library, caller, part = 0x150, 0x250, 0x350, 0x550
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
		{"in a part of it", pause.Stack{At: []uint64{part, caller}}, 1, false, false, false},
		{"a part is what the thread is for", pause.Stack{At: []uint64{caller, part}}, 1, true, false, false},
		{"not there yet", pause.Stack{At: []uint64{caller}}, 0, false, false, true},
	} {
		o := &old{body: (&body{span: span{0x100, 0x200}}).add([]link.Span{{From: 0x500, To: 0x600}})}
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
		{"a stack can't be read, three times", []pause.Stack{{Cut: true, Lost: true}}, func(f *replaced) { f.old[2].missed = enough }, nil},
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
		s := &Session{running: running{replaced: map[uint64]*replaced{f.at: f}}}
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

func TestLost(t *testing.T) {
	const inside, caller = 0x150, 0x350
	f := &replaced{live: &body{span: span{0x100, 0x200}}}
	for _, c := range []struct {
		name       string
		stacks     []pause.Stack
		left, lost bool
	}{
		{"nobody is there", []pause.Stack{{At: []uint64{caller}}}, true, false},
		{"one is", []pause.Stack{{At: []uint64{inside, caller}}}, false, false},
		{"one can't be read", []pause.Stack{{At: []uint64{caller}}, {At: []uint64{caller}, Cut: true, Lost: true}}, false, true},
		{"one is, and another can't be read", []pause.Stack{{At: []uint64{inside}}, {Cut: true, Lost: true}}, false, false},
	} {
		if left, lost := f.left(c.stacks), f.lost(c.stacks); left != c.left || lost != c.lost {
			t.Errorf("%s: left %v, lost %v", c.name, left, lost)
		}
	}
	o := &old{body: f.live}
	cut, lost := pause.Stack{Cut: true}, pause.Stack{Cut: true, Lost: true}
	deeper := move.Depth{More: 16}
	if elsewhere := (pause.Stack{At: []uint64{caller}}); !f.fits(deeper, nil, []pause.Stack{elsewhere}) || f.fits(deeper, nil, []pause.Stack{elsewhere, lost}) {
		t.Error("a deeper frame has to fit on each stack that may need it")
	}
	for room, fits := range map[uint64]bool{1000: false, 1100: true} { // 100 for what it calls anyway, and 16 times as much as it adds
		s := pause.Stack{At: []uint64{inside, caller}, SP: []uint64{0x9000, 0x9000}, Low: 0x9000 - room}
		if f.fits(move.Depth{More: 80, Anyway: 100, Extra: 60}, nil, []pause.Stack{s}) != fits {
			t.Errorf("%d bytes are left: fits isn't %v", room, fits)
		}
	}
	silent := pause.Stack{Cut: true, Lost: true, Silent: true}
	if why := unseen([]pause.Stack{silent, {}}); why != errSilent {
		t.Error(why)
	}
	if why := unseen([]pause.Stack{silent, lost}); why != errLost {
		t.Error(why)
	}
	for i, c := range []struct {
		stacks []pause.Stack
		done   bool
		blind  int
	}{
		{[]pause.Stack{cut}, false, 0},
		{[]pause.Stack{cut}, false, 0},
		{[]pause.Stack{cut, lost}, false, 1},
		{[]pause.Stack{lost}, false, 2},
		{[]pause.Stack{lost}, false, 3},
		{[]pause.Stack{lost, {At: []uint64{inside}}}, false, 0},
		{[]pause.Stack{lost}, false, 1},
		{[]pause.Stack{{}}, true, 0},
	} {
		if o.find(c.stacks, func(uint64) bool { return false }, false); o.done != c.done || o.blind != c.blind {
			t.Errorf("look %d: done %v, blind %d", i+1, o.done, o.blind)
		}
	}
}

// blinded sees stacks as the agent on macOS sees one that the program made.
type blinded struct {
	pause.Pauser
	after *int // so many looks
}

func (b blinded) Stacks(own [][2]uint64) ([]pause.Stack, error) {
	if *b.after--; *b.after >= 0 {
		return b.Pauser.Stacks(own)
	}
	return []pause.Stack{{Thread: 1, At: []uint64{1}, Cut: true, Lost: true}}, nil
}

func TestMainUnseen(t *testing.T) {
	t.Parallel()
	g := startGame(t)
	if g.pauser == nil {
		t.Skip("no ptrace")
	}
	g.pauser = blinded{g.pauser, new(int)}
	g.Rebuilds = false
	res := g.save("main one", "main two")
	if res.Stays != "main" || !errors.Is(res.Why, errLost) || slices.Contains(res.Patched, res.Stays) {
		t.Errorf("patched %q, and %q stays because %v", res.Patched, res.Stays, res.Why)
	}
	if !g.inside(g.units[0], []string{"main"}) {
		t.Error("nobody is in main, it says")
	}
	g.save("main one", "main two", "play one", "play two")
	var old Old
	for end := time.Now().Add(10 * time.Second); len(old.Unknown) == 0 && time.Now().Before(end); time.Sleep(LookEvery) {
		old = g.Look()
	}
	if len(old.Unknown) != 1 || !errors.Is(old.Why, errLost) {
		t.Errorf("%+v", old)
	}
}

func TestMainUnseenLater(t *testing.T) {
	t.Parallel()
	g := startGame(t)
	if g.pauser == nil {
		t.Skip("no ptrace")
	}
	once := 1
	g.pauser, g.Rebuilds = blinded{g.pauser, &once}, false
	if res := g.save("main one", "main two"); errors.Is(res.Why, errLost) {
		return // clang: the new frame is deeper
	} else if res.Stays != "" {
		t.Fatalf("it stays: %v", res.Why)
	}
	g.round("main one")
	g.round("main two")
}

func TestStaysDescribed(t *testing.T) {
	s := &Session{running: running{objects: []object{{id: 1, funcs: []span{{0x100, 0x200}}}}, replaced: map[uint64]*replaced{0x100: {old: []*old{{body: &body{at: 0x100}}}}}}}
	if s.undescribe([]pause.Stack{{Cut: true, Lost: true}}); len(s.objects) != 1 {
		t.Error("a debugger can't see any more what a thread may still run")
	}
}

// partial is an agent whose system fails in the middle of a change.
func partial(t *testing.T) *agent.Conn {
	t.Helper()
	here, there := net.Pipe()
	t.Cleanup(func() { here.Close() })
	go func() {
		say := func(failed uint32, b []byte) {
			head := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, failed), uint32(len(b)))
			there.Write(append(head, b...))
		}
		hello, _ := binary.Append(nil, binary.LittleEndian, agent.Hello{Page: 4096})
		say(0, hello)
		var head [8]byte
		for n := 0; ; n++ {
			if _, err := io.ReadFull(there, head[:]); err != nil {
				return
			}
			io.CopyN(io.Discard, there, int64(binary.LittleEndian.Uint32(head[4:])))
			if n < 2 && binary.LittleEndian.Uint32(head[:]) == 5 {
				say(1, []byte("mach_vm_remap: 3, and only some functions have their new code"))
			} else {
				say(0, make([]byte, 8))
			}
		}
	}()
	c, err := agent.Greet(here)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPartly(t *testing.T) {
	s := &Session{running: running{Conn: partial(t)}}
	if err := s.partly(); err != nil {
		t.Error(err)
	}
	var why string
	for range 2 {
		if _, err := s.Conn.Redirect(agent.Code{Jumps: [][2]uint64{{0x1000, 0x2000}}}, 5, nil, &why, nil); err != agent.ErrPartly {
			t.Error(err)
		}
	}
	var re *link.Restart
	if err := s.change(nil, nil, nil, &Result{}, carry{}, true, nil); !errors.As(err, &re) || re.Reasons[0] != agent.ErrPartly.Error() {
		t.Error(err)
	}
}

func TestFrameless(t *testing.T) {
	t.Parallel()
	g := startGame(t)
	some := pause.Code{From: 16, To: 32}
	for _, c := range []struct {
		name  string
		hides bool
		set   func()
	}{
		{"frame pointers aren't needed", false, func() {
			g.chained, g.units[0].Args = false, append(slices.Clone(g.units[0].Args), "-fomit-frame-pointer")
		}},
		{"they are", true, func() { g.chained = true }},
		{"all code keeps them", false, func() {
			g.units[0].Args = slices.DeleteFunc(g.units[0].Args, func(a string) bool { return a == "-fomit-frame-pointer" })
		}},
	} {
		c.set()
		stacks, err := g.stacks()
		if err != nil || len(stacks) == 0 || stacks[0].Lost != c.hides {
			t.Errorf("%s: %+v, %v", c.name, stacks, err)
		}
		if _, err := g.rewrite(agent.Code{}, nil); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if g.pauser == nil && !c.hides {
			continue
		}
		_, err = g.rewrite(agent.Code{}, &agent.Avoid{})
		if errors.Is(err, agent.ErrStacks) != c.hides {
			t.Errorf("%s, and the layout changed: %v", c.name, err)
		}
		var re *link.Restart
		if _, err = g.rewrite(agent.Code{}, nil, some); errors.As(err, &re) != c.hides {
			t.Errorf("%s, and a function must have ended: %v", c.name, err)
		}
	}
}

// On macOS, a stack goes on into the library that started the thread.
func TestStandard(t *testing.T) {
	s := &Session{exe: &module{prog: &link.Program{Globals: map[string]*link.Known{
		"_ZNSt6threadC2Ev": {Addr: 0x1100, Size: 0x100}, "caller": {Addr: 0x1200, Size: 0x100},
	}}}}
	s.exe.at.From, s.exe.at.To = 0x1000, 0x2000
	for pc, want := range map[uint64]bool{0x1180: true, 0x1280: false, 0x9000: true} {
		if s.standard(pc) != want {
			t.Errorf("%#x: %v", pc, !want)
		}
	}
}

func TestInC(t *testing.T) {
	for text, want := range map[string]string{
		"_main":                          "main",
		"__private":                      "_private",
		"_work refers to *_table (_far)": "work refers to *table (far)",
		"__ZN3App3runEv calls _far":      "__ZN3App3runEv calls far",
		"_part.c changed":                "_part.c changed",
		"some_name stays":                "some_name stays",
	} {
		if got := inC(text); got != want {
			t.Errorf("%s: %s, want %s", text, got, want)
		}
	}
}
