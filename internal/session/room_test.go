package session

import (
	"encoding/binary"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

const mib = 1 << 20

// house is a program whose agent has the given addresses for more memory.
type house struct {
	*Session
	asked [][3]uint64 // from, to, size
	give  []uint64
}

func newHouse(t *testing.T, jump, exe uint64) *house { return housed(t, jump, exe, 64*mib) }

func housed(t *testing.T, jump, exe, size uint64) *house {
	t.Helper()
	ours, theirs := net.Pipe()
	t.Cleanup(func() { ours.Close() })
	h := &house{}
	le := binary.LittleEndian
	answer := func(kind uint32, b []byte) {
		theirs.Write(append(le.AppendUint32(le.AppendUint32(nil, kind), uint32(len(b))), b...))
	}
	go func() {
		first := agent.Hello{Exe: exe, FirstPool: exe - 80*mib, FirstSize: size, Page: 4096}
		b, _ := binary.Append(nil, le, first)
		answer(0, b)
		var head [8]byte
		for {
			if _, err := io.ReadFull(theirs, head[:]); err != nil {
				return
			}
			b := make([]byte, le.Uint32(head[4:]))
			io.ReadFull(theirs, b)
			if len(h.give) == 0 {
				answer(1, []byte("no free memory near the program"))
				continue
			}
			h.asked = append(h.asked, [3]uint64{le.Uint64(b), le.Uint64(b[8:]), le.Uint64(b[16:])})
			at := h.give[0]
			h.give = h.give[1:]
			answer(0, le.AppendUint64(nil, at))
		}
	}()
	c, err := agent.Greet(ours)
	if err != nil {
		t.Fatal(err)
	}
	h.Session = &Session{running: running{Conn: c}, exe: aModule("app", jump, exe)}
	h.firstRoom(c)
	h.house(h.exe)
	return h
}

func aModule(name string, jump, at uint64) *module {
	return &module{path: name, prog: &link.Program{JumpSize: jump, Page: 4096, Blocks: new(uint64)}, at: agent.Image{From: at, To: at + mib}}
}

func (m *module) spend(code, data uint64) {
	m.prog.Code, m.prog.DataAt = m.prog.Code+code, m.prog.DataAt+data
}

func TestGrow(t *testing.T) {
	const exe = 0x555500000000
	h := newHouse(t, 5, exe)
	first := room{exe - 80*mib, exe - 64*mib, exe - 64*mib, exe - 49*mib}
	region := span{exe - 48*mib, exe - 16*mib}
	if m := h.exe; m.left() != first || m.rooms.slots != region || h.hookAt != first.dataEnd {
		t.Fatalf("%+v %+v %#x", m.left(), m.rooms, h.hookAt)
	}
	if !slices.Equal(h.Rooms(), []Room{{In: "app", CodeSize: 16 * mib, DataSize: 15 * mib}}) {
		t.Errorf("%+v", h.Rooms())
	}

	h.exe.spend(12*mib, 0)
	if text := h.filling(); text != nil {
		t.Errorf("at 75%%: %q", text)
	}
	h.exe.spend(mib, 0)
	h.give = []uint64{exe - 200*mib}
	if text := h.filling(); len(text) != 1 || text[0] != "the memory for new code is 81% full; hcc has reserved more" {
		t.Errorf("%q", text)
	}
	if !slices.Equal(h.asked, [][3]uint64{{exe - 80*mib, exe + mib, 32 * mib}}) {
		t.Errorf("asked for %#x", h.asked)
	}
	if text := h.filling(); text != nil {
		t.Errorf("again: %q", text)
	}
	if got := h.Rooms()[0]; got != (Room{"app", 13 * mib, 32 * mib, 0, 31 * mib}) {
		t.Errorf("%+v", got)
	}

	// What doesn't fit gets a larger room. The spare one stays for the rest.
	h.give = []uint64{exe - 300*mib}
	if err := h.exe.prog.NewPool(h.exe.prog, 20*mib); err != nil {
		t.Fatal(err)
	}
	if got := h.asked[1]; got != [3]uint64{exe - 200*mib, exe + mib, 40 * mib} {
		t.Errorf("asked for %#x", got)
	}
	if m := h.exe; m.left() != (room{exe - 300*mib, exe - 280*mib, exe - 280*mib, exe - 260*mib}) {
		t.Errorf("%#x", m.left())
	}
	h.exe.spend(20*mib, 0)
	if text := h.filling(); len(text) != 1 || !strings.Contains(text[0], "100% full; hcc has reserved more") {
		t.Errorf("%q", text)
	}
	if err := h.grow(h.exe, 4096); err != nil || h.exe.left() != halves(exe-200*mib, 32*mib) {
		t.Fatalf("%#x %v", h.exe.left(), err)
	}

	*h.exe.prog.Blocks = link.ThreadLocals * 9 / 10
	if text := h.filling(); len(text) != 1 || text[0] != "the memory for new thread-local variables is 89% full: the program needs a restart before long" {
		t.Errorf("%q", text)
	}
	if text := h.filling(); text != nil {
		t.Errorf("again: %q", text)
	}
	h.exe.spend(0, 15*mib)
	if text := h.filling(); len(text) != 1 || text[0] != "the memory for new code is 93% full, and no more is free near the program: the program needs a restart before long" {
		t.Errorf("%q", text)
	}
	var re *link.Restart
	if err := h.grow(h.exe, 4096); !errors.As(err, &re) || re.Reasons[0] != "the memory for new code is full, and no more is free near the program" {
		t.Errorf("%v", err)
	}
	if h.exe.left().code != exe-200*mib || !h.exe.rooms.spare.empty() {
		t.Errorf("after the failure: %+v", h.exe.rooms)
	}
	if code := h.newCode(); !slices.Equal(code, [][2]uint64{{exe - 80*mib, exe - 64*mib}, {exe - 300*mib, exe - 280*mib}, {exe - 200*mib, exe - 184*mib}}) {
		t.Errorf("%#x", code)
	}
	h.Conn.Close()
	if err := h.grow(h.exe, 4096); err == nil || errors.As(err, &re) {
		t.Errorf("the program is gone: %v", err)
	}
}

// Slots that a distance of breakpoints leads to are far below their functions.
func TestGrowSlots(t *testing.T) {
	const exe = 0x555500000000
	h := newHouse(t, 5, exe)
	h.exe.rooms.slots = h.exe.rooms.slots.with(span{exe - 858*mib, exe - 858*mib + slotSize})
	h.give = []uint64{exe - 900*mib}
	if err := h.grow(h.exe, 0); err != nil || h.asked[0][0] != exe-858*mib {
		t.Errorf("asked for %#x, %v", h.asked, err)
	}
}

func TestLibraryRooms(t *testing.T) {
	const exe, lib = 0x555500000000, 0x7ffff0000000
	h := newHouse(t, 5, exe)
	one, two, far := aModule("libone.so", 5, lib), aModule("libtwo.so", 5, lib+16*mib), aModule("libfar.so", 5, exe+500*mib)
	for _, m := range []*module{one, two, far} {
		h.house(m)
		h.libs = append(h.libs, m)
	}
	if len(h.Rooms()) != 1 || h.filling() != nil {
		t.Errorf("no library was patched: %+v", h.Rooms())
	}

	h.give = []uint64{lib - 40*mib, lib - 60*mib}
	if err := one.prog.NewPool(one.prog, 100); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.asked, [][3]uint64{{lib, lib + mib, 32 * mib}, {lib - 40*mib, lib + mib, 8 * mib}}) {
		t.Errorf("asked for %#x", h.asked)
	}
	if one.left() != halves(lib-60*mib, 8*mib) || one.rooms.region != lib-40*mib {
		t.Errorf("%+v", one.rooms)
	}
	h.give = []uint64{lib - 80*mib}
	if err := h.grow(two, 0); err != nil || two.rooms.region != one.rooms.region {
		t.Errorf("a region of its own: %+v, %v", two.rooms, err)
	}
	h.give = []uint64{exe + 400*mib}
	if err := h.grow(far, 0); err != nil || far.rooms.region != h.exe.rooms.region {
		t.Errorf("a region of its own: %+v, %v", far.rooms, err)
	}

	one.spend(3*mib+mib/2, mib)
	if text := h.filling(); len(text) != 1 || text[0] != "the memory for new code of libone.so is 87% full, and no more is free near it: the program needs a restart before long" {
		t.Errorf("%q", text)
	}
	h.give = []uint64{lib - 100*mib}
	if err := h.grow(one, 0); err != nil {
		t.Fatal(err)
	}
	one.spend(mib, 4096)

	h.libs = h.libs[1:]
	h.vacate(one)
	if text := h.newCode(); !slices.ContainsFunc(text, func(r [2]uint64) bool { return r == [2]uint64{lib - 60*mib, lib - 56*mib} }) ||
		!slices.ContainsFunc(text, func(r [2]uint64) bool { return r == [2]uint64{lib - 100*mib, lib - 99*mib} }) {
		t.Errorf("the code of a closed library is forgotten: %#x", text)
	}
	rest := room{lib - 99*mib, lib - 96*mib, lib - 96*mib + 4096, lib - 92*mib}
	if !slices.Equal(h.free, []room{rest}) {
		t.Errorf("%#x is free", h.free)
	}
	want := Room{"closed libraries", 5 * mib, 8 * mib, 4*mib + 4096, 8 * mib}
	if all := h.Rooms(); all[len(all)-1] != want {
		t.Errorf("%+v, want %+v", all[len(all)-1], want)
	}

	if err := h.grow(far, 0); err == nil {
		t.Errorf("libfar.so got what was free near the others: %+v", far.rooms)
	}
	if err := h.grow(two, 5*mib); err == nil {
		t.Errorf("libtwo.so got too little: %+v", two.rooms)
	}
	if err := h.grow(two, 0); err != nil || two.left() != rest || len(h.free) != 0 {
		t.Errorf("%+v, %v", two.rooms, err)
	}
	two.spend(mib, mib)
	h.libs = h.libs[1:]
	h.vacate(two)
	if len(h.closed) != 3 || !slices.Contains(h.closed, room{lib - 100*mib, lib - 98*mib, lib - 96*mib, lib - 95*mib + 4096}) {
		t.Errorf("%#x", h.closed)
	}
}

// There can be little memory near a program that was running already.
func TestSmallPool(t *testing.T) {
	const exe = 0x100000000
	for size, want := range map[uint64]room{
		mib:     {exe - 80*mib, exe - 80*mib + mib/2, exe - 80*mib + mib/2, exe - 79*mib - mib/4},
		2 * mib: {exe - 80*mib, exe - 79*mib, exe - 79*mib, exe - 78*mib - mib/2},
		8 * mib: {exe - 80*mib, exe - 76*mib, exe - 76*mib, exe - 73*mib},
	} {
		h := housed(t, 4, exe, size)
		if got := h.exe.left(); got != want || h.hookAt != want.dataEnd || h.told(true)+h.hookSize/2 != exe-80*mib+size {
			t.Errorf("%d MB: %+v, want %+v, hooks at %#x", size/mib, got, want, h.hookAt)
		}
	}
}

// A pointer in the data of a patch isn't one that the program has stored.
func TestPlaced(t *testing.T) {
	const exe, lib = 0x555500000000, 0x7ffff0000000
	h := newHouse(t, 5, exe)
	one, gone := aModule("libone.so", 5, lib), room{code: lib - 200*mib, codeEnd: lib - 199*mib, data: lib - 199*mib, dataEnd: lib - 198*mib}
	h.house(one)
	h.libs, h.closed = []*module{one}, []room{gone}
	h.give = []uint64{exe - 200*mib, lib - 40*mib, lib - 60*mib}
	for _, m := range []*module{h.exe, one} {
		if err := h.grow(m, 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.exe.rooms.all) != 2 || len(one.rooms.all) == 0 {
		t.Fatalf("%+v %+v", h.exe.rooms, one.rooms)
	}
	for _, r := range slices.Concat(h.exe.rooms.all, one.rooms.all, h.closed) {
		for at, code := range map[uint64]bool{r.code: true, r.codeEnd - 1: true, r.data: false, r.dataEnd - 1: false} {
			if !h.placed(at) || h.added(at) != code {
				t.Errorf("%#x of %+v: placed %v, added %v", at, r, h.placed(at), h.added(at))
			}
		}
	}
	if !h.placed(h.hookAt) || h.placed(exe) || h.placed(lib) || h.placed(h.hookAt+hookRoom) {
		t.Error("the program's own memory counts as hotcraft's, or the other way around")
	}
}

func TestReach(t *testing.T) {
	const g = 1 << 30
	for _, c := range []struct {
		jump, from, to uint64
		want           bool
	}{
		{5, 0x555500000000, 0x555500000000 + 2*g - mib, true},
		{5, 0x555500000000, 0x555500000000 + 2*g, false},
		{5, 0x400000, 2*g - mib, true},
		{5, 0x400000, 2 * g, false}, // -no-pie code has absolute addresses
		{4, 0x555500000000, 0x555500000000 + 128*mib, true},
		{4, 0x555500000000, 0x555500000000 + 129*mib, false},
	} {
		if aModule("", c.jump, 0).reach(span{c.from, c.to}) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

// Each of these is only the first or the latest of several: other code asks
// newCode, text, left or grow.
func TestOneRoom(t *testing.T) {
	names := map[string][]string{
		"FirstPool": {"room.go"}, "FirstSize": {"room.go"}, "regions": {"room.go", "jumps.go"},
		"CodeEnd": {"room.go", "ran.go"}, "DataEnd": {"room.go", "ran.go"},
	}
	files, _ := filepath.Glob("*.go")
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(*ast.SelectorExpr); ok {
				if in, ok := names[e.Sel.Name]; ok && !slices.Contains(in, path) {
					t.Errorf("%v uses %s", set.Position(e.Pos()), e.Sel.Name)
				}
			}
			return true
		})
	}
}
