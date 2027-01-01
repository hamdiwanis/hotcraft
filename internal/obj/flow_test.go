package obj

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Each m1 to m9 marks a place in the code. The number after "past" lists those
// from which one is not called again.
var flows = []struct{ name, code, past string }{
	{"moved out of a loop", "m1; call one; 1: m2; call out; m3; jmp 1b", "23"},
	{"in a loop", "1: m1; call one; m2; jmp 1b", ""},
	{"sometimes in a loop", "1: m1; testl %eax, %eax; je 2f; call one; 2: m2; jmp 1b", ""},
	{"in the loop around another one", "1: m1; call one; 2: m2; decl %eax; jne 2b; m3; jmp 1b", "2"},
	{"in the inner loop only", "1: m1; 2: call one; m2; decl %eax; jne 2b; m3; jmp 1b", ""},
	{"no loop", "m1; call one; m2; ret", "2"},
	{"two of them", "m1; call one; m2; call one; m3; ret", "23"},
	{"a jump to it at the end", "m1; call out; m2; jmp one", ""},
	{"in a part", "1: m1; jne 3f; 2: m2; jmp 1b; .section .text.flow.cold,\"ax\"; .type flow.cold,@function; flow.cold: 3: m3; call one; jmp 2b; .size flow.cold, .-flow.cold", ""},
	{"before a part", "m1; call one; 1: m2; jne 3f; 2: m3; jmp 1b; .section .text.flow.cold,\"ax\"; .type flow.cold,@function; flow.cold: 3: call out; jmp 2b; .size flow.cold, .-flow.cold", "23p"},
	{"the program ends before it", "m1; jne 1f; 2: call one; m2; ret; 1: m3; call abort; jmp 2b", "23"},
	{"another call before it", "m1; jne 1f; 2: call one; m2; ret; 1: m3; call out; jmp 2b", "2"},
	{"a loop with two entrances", "m1; call one; jne 2f; 1: m2; 2: m3; jne 1b; ret", "123p"},
	{"never", "m1; call out; m2; ret", ""},
}

func TestPast(t *testing.T) {
	var defines strings.Builder
	for i := range 9 {
		fmt.Fprintf(&defines, ".macro m%d\nmovl $0x5a5a5a%02x, %%ecx\n.endm\n", i+1, i+1)
	}
	for _, c := range flows {
		text := fmt.Sprintf("__asm__(%q);\n", defines.String()+`.section .text.one,"ax"; .type one,@function; one: ret; .size one, .-one
.section .text.flow,"ax"; .globl flow; .type flow,@function; flow: `+strings.ReplaceAll(c.code, "; .section", "; .size flow, .-flow; .section")+`; .ifndef flow.cold; .size flow, .-flow; .endif; .text`)
		f := compile(t, ".c", text+"int unused;\n", intel(t)...)
		a := def(f, "flow").Atom
		pieces, parts := f.Past(a, func(s *Sym) bool { return s.Atom == def(f, "one").Atom })
		got := ""
		for i := range 9 {
			mark := binary.LittleEndian.AppendUint32([]byte{0xb9}, uint32(0x5a5a5a01+i))
			at := bytes.Index(a.Data, mark)
			if at >= 0 && slices.ContainsFunc(pieces, func(p [2]uint64) bool { return p[0] <= uint64(at) && uint64(at) <= p[1] }) {
				got += fmt.Sprint(i + 1)
			}
		}
		if parts {
			got += "p"
		}
		if got != c.past {
			t.Errorf("%s: %q, want %q (%v)", c.name, got, c.past, pieces)
		}
	}
}

func TestPastCases(t *testing.T) {
	const text = `
int out(int);
extern int n;
static int __attribute__((noinline)) one(int x) { return x * 3 + n; }
void flow(int x) {
	for (;;) {
		switch (x = out(x)) {
		case 0: x = out(5); break;
		case 1: x = one(out(4)); break;
		case 2: x = out(x + 7) * 2; break;
		case 3: x = out(1) + 9; break;
		case 4: x = out(3) - 4; break;
		case 5: x = out(9) / 3; break;
		case 6: x = out(6); break;
		case 7: x = one(out(7)); break;
		case 8: x = out(x + 8) * 3; break;
		case 9: x = out(2) + 7; break;
		case 10: x = out(5) - 9; break;
		case 11: x = out(8) / 5; break;
		}
	}
}
`
	f := compile(t, ".c", text, "-O2")
	is := func(s *Sym) bool { return s.Atom != nil && s.Atom != def(f, "flow").Atom }
	a := def(f, "flow").Atom
	pieces, parts := f.Past(a, is)
	pieces = slices.DeleteFunc(pieces, func(p [2]uint64) bool { // padding between the cases
		in, _ := f.decode(a.Data[p[0]:])
		return p[0] == p[1] && in.Kind == x86.Nop
	})
	if len(pieces) > 0 || parts {
		t.Errorf("%v %v", pieces, parts)
	}
}

func TestEffects(t *testing.T) {
	f := compile(t, ".c", `
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
static int n, m;
int (*pointer)(int);
int writes(int x) { n = x; return x; }
int adds(int x) { n += x; return x; }
int counts(int x) { n++; return x; }
int flips(int x) { n = ~n; return x; }
int doubles(int x) { n <<= 1; return x; }
int reads(int x) { return n + x; }
int compares(int x) { return n == x; }
int compares5(int x) { return n == 5 ? x : 3; }
int sees(int *x) { return *x + (int)strlen((char *)x); }
int prints(int x) { return printf("%d", x) + n; }
int points(int x) { return pointer(x) + 1; }
int jumps(int x) { return pointer(x); }
int ends(int x) { if (x) abort(); return 1; }
int picks(int x) {
	switch (x) {
	case 0: return n * 3;
	case 1: return n / 7;
	case 2: return n ^ 5;
	case 3: return m;
	case 4: return n % 9;
	case 5: return n + 11;
	case 6: return n << 3;
	}
	return 1;
}
void none(int x) { m = x; }
int *address(void) { return &m; }
`, "-O2")
	for name, want := range map[string]string{
		"writes": "w", "adds": "w", "counts": "w", "flips": "w", "doubles": "w", "reads": "", "compares": "", "compares5": "", "picks": "", "sees": "strlen",
		"prints": "printf", "points": "?", "jumps": "?", "ends": "abort",
	} {
		w, calls := f.Effects(def(f, name).Atom)
		var got []string
		if w {
			got = append(got, "w")
		}
		for _, s := range calls {
			if s == nil {
				got = append(got, "?")
			} else {
				got = append(got, strings.Trim(strings.TrimSuffix(s.Name, "_chk"), "_"))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		if !f.Returns(def(f, name).Atom) {
			t.Errorf("%s has a result", name)
		}
	}
	if f.Returns(def(f, "none").Atom) {
		t.Error("none has no result")
	}
	for name, want := range map[string]string{"strlen": "pure", "sinf": "pure", "memcmp": "pure", "isalpha": "pure", "memcpy": "pure", "__memset_chk": "pure", "printf": "",
		"strtol": "", "random": "", "abort": "ends", "__cxa_throw": "ends", "_ZSt20__throw_length_errorPKc": "ends", "__ZNSt3__120__throw_length_errorB8ne180100EPKc": "ends", "_ZSt9terminatev": "ends", "_Exit": "ends", "__assert_fail": "ends", "ending": ""} {
		s := &Sym{Name: name}
		if got := map[bool]string{true: "pure"}[Pure(s)] + map[bool]string{true: "ends"}[NeverReturns(s)]; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestFlowOnArm64(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("only clang compiles for other systems")
	}
	t.Setenv("CC", clang)
	f := compile(t, ".c", `
int out(int);
static int n;
static int __attribute__((noinline)) one(int x) { return x * 3; }
int writes(int x) { n = x; return x; }
int reads(void) { return n; }
void outside(int x) { int r = one(x); for (;;) { x = out(x); if (x == 3) out(r); } }
void in(int x) { for (;;) { x = one(out(x)); if (x == 3) out(8); } }
int once(int x) { int r = one(x); out(5); return r; }
`, "-O2", "-target", "arm64-apple-macos13")
	is := func(s *Sym) bool { return s.Atom == f.Defs["_one"].Atom }
	for name, past := range map[string]int{"_reads": 0, "_outside": 1, "_in": 0, "_once": 1} {
		if pieces, parts := f.Past(f.Defs[name].Atom, is); len(pieces) != past || parts {
			t.Errorf("%s: %v, want %d pieces", name, pieces, past)
		}
	}
	for name, want := range map[string]bool{"_writes": true, "_reads": false, "_one": false} {
		if w, calls := f.Effects(def(f, name).Atom); w != want || len(calls) > 0 {
			t.Errorf("%s: writes %v, calls %d", name, w, len(calls))
		}
	}
}

func TestAgain(t *testing.T) {
	const source = `
int waits(volatile int *p) { while (*p) {} return 1; }
int waits2(volatile int *p) { int n = 0; while (*p) n++; return n; }
int once(volatile int *p) { return *p + 1; }
`
	f := compile(t, ".c", source, append(intel(t), "-O2", "-fcf-protection=none", "-fno-align-loops")...)
	for name, want := range map[string]bool{"waits": true, "waits2": false, "once": false} {
		if got := f.Again(def(f, name).Atom); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// TestRestarts is about code that only the program has.
func TestRestarts(t *testing.T) {
	arm := func(words ...uint32) (b []byte) {
		for _, w := range words {
			b = le.AppendUint32(b, w)
		}
		return b
	}
	for name, c := range map[string]struct {
		x86, arm []byte
		want     bool
	}{
		"it returns":       {[]byte{0x90, 0xc3}, arm(0xd503201f, 0xd65f03c0), false},
		"a loop in it":     {[]byte{0x90, 0x90, 0xeb, 0xfd}, arm(0xd503201f, 0xd503201f, 0x17ffffff), false},
		"all of it":        {[]byte{0x90, 0xeb, 0xfd}, arm(0xd503201f, 0x17ffffff), true},
		"it goes away":     {[]byte{0x90, 0xeb, 0x20}, arm(0xd503201f, 0x14000008), true},
		"through a table":  {[]byte{0x90, 0xff, 0xe0}, arm(0xd503201f, 0xd61f0000), true},
		"a call of itself": {[]byte{0x90, 0xe8, 0xfa, 0xff, 0xff, 0xff, 0xc3}, arm(0xd503201f, 0x97ffffff, 0xd65f03c0), false},
		"nothing":          {nil, nil, true},
	} {
		if got := (&File{}).Restarts(c.x86); got != c.want {
			t.Errorf("x86-64, %s: %v", name, got)
		}
		if got := (&File{arm64: true}).Restarts(c.arm); got != c.want {
			t.Errorf("arm64, %s: %v", name, got)
		}
	}
}
