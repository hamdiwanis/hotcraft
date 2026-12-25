package link

import (
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// TestGuardARM64 checks code that no test runs on Linux x86-64: a destructor
// returns at once for an object that was left behind.
func TestGuardARM64(t *testing.T) {
	k := &Known{Addr: 0x5000}
	p := &Program{JumpSize: 4, left: map[uint64][][2]uint64{k.Addr: {{0x123456789abc, 0x20018}}}}
	l := &linker{Program: p, patch: &Patch{CodeAddr: 0x10000}}
	if to := l.guard(&Known{}, 0x12000); to != 0x12000 {
		t.Errorf("a function without such objects starts at %#x", to)
	}
	if at := l.guard(k, 0x12000); at != 0x10000 {
		t.Errorf("starts at %#x", at)
	}
	var got []uint32
	for b := l.patch.Code; len(b) > 0; b = b[4:] {
		got = append(got, le.Uint32(b))
	}
	want := []uint32{
		0xd2935790, // mov x16, #0x9abc
		0xf2aacf10, // movk x16, #0x5678, lsl #16
		0xf2c24690, // movk x16, #0x1234, lsl #32
		0xd2800311, // mov x17, #0x18
		0xf2a00051, // movk x17, #0x2, lsl #16
		0xcb100010, // sub x16, x0, x16
		0xeb11021f, // cmp x16, x17
		0x54000042, // b.hs .+8
		0xd65f03c0, // ret
		0x140007f7, // b 0x12000
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %x\nwant %x", got, want)
	}
}

// The unwinder may have kept a pointer to the table of the old code, and that
// is still the right one for it.
func TestExceptionTable(t *testing.T) {
	const f = "struct D { ~D(); int n; }; int other(int); extern const int limit = LIMIT; int f(int n) { D d = {n}; return other(limit) MORE; }"
	const rest = "struct D { ~D(); int n; }; D::~D() {} int other(int n) { return n; } extern \"C\" int __gxx_personality_v0() { return 0; } extern \"C\" void _Unwind_Resume() {}"
	for goos, cc := range compilers() {
		for _, cc := range cc {
			t.Run(cc[0]+" "+goos, func(t *testing.T) {
				cc = append(cc, "-x", "c++", "-fno-stack-protector")
				make := func(limit, more string) *obj.File {
					return object(t, cc, strings.NewReplacer("LIMIT", limit, "MORE", more).Replace(f))
				}
				p := started(goos, map[string]*obj.File{"a.c": make("1", ""), "b.c": object(t, cc, rest)})
				for _, c := range []struct{ limit, more, moved string }{{"1", "+ other(2) + other(3)", ""}, {"2", "", "limit"}} {
					l, err := p.Link([]Change{{Source: "a.c", New: make(c.limit, c.more)}})
					if err != nil {
						t.Fatal(err)
					}
					l.Commit()
					var moved []string
					for _, m := range l.Moved {
						moved = append(moved, strings.TrimLeft(m.Name, "_"))
					}
					if got := strings.Join(moved, " "); got != c.moved {
						t.Errorf("%q moved, want %q", got, c.moved)
					}
				}
			})
		}
	}
}
