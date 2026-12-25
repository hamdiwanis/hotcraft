package move

import (
	"fmt"
	"strings"
	"testing"
)

func TestTrampoline(t *testing.T) {
	const at, to, flag = 0x10000, 0x12340, 0x10800
	run := &Func{fp: -16}
	for _, c := range []struct {
		name string
		plan Plan
		sp   int64
		want string
	}{
		{"x86-64", Plan{Target: &Func{fp: -16}, Back: []Register{{3, -24}, {12, -32}}}, -0x60,
			// mov dword [flag], 1; mov rbx, [rbp-8]; mov r12, [rbp-16]; lea rsp, [rbp-80]; jmp to
			"c705 f6070000 01000000 488b9df8ffffff 4c8ba5f0ffffff 488da5b0ffffff e9 1c230000"},
		{"arm64", Plan{Target: &Func{fp: -16, arm: true}}, -0x13d0,
			// mov w17, 1; ldr x16, flag; str w17, [x16]; sub sp, x29, 0x13c0; ldr x16, to; br x16
			"31008052 f0000058 110200b9 b00740d1 1f020fd1 b0000058 00021fd6 00000000 0008010000000000 4023010000000000"},
	} {
		b, err := c.plan.Trampoline(Jump{SP: c.sp}, run, at, to, flag)
		if got := fmt.Sprintf("%x", b); err != nil || got != strings.ReplaceAll(c.want, " ", "") {
			t.Errorf("%s: %s, want %s (%v)", c.name, got, c.want, err)
		}
		if len(b) > TrampolineSize {
			t.Errorf("%s takes %d bytes", c.name, len(b))
		}
	}
	p := Plan{Target: &Func{}}
	if _, err := p.Trampoline(Jump{}, run, at, at+1<<32, flag); err == nil {
		t.Error("a jump over 4 GB")
	}
}

func TestLoosen(t *testing.T) {
	const asm = "run:  # @run\n.LFB0:\n\tpushq\t%rbp\n\tsubq\t$32, %rsp\n\tmovl\t$1, -4(%rbp)\n\taddq\t$8, %rsp\n\tcall\trest\n" +
		"\tmovq\t%rsp, %rax\n\tvmovups\t%ymm0, 32(%rsp)\n" +
		"\taddq\t$352, %rsp  # imm = 0x160\n\tpopq\t%rbp\n\tret\n\t.size\trun, .-run\nother:\n\tmovl\t$1, -4(%rbp)\n"
	const want = "run:  # @run\n.LFB0:\n\tpushq\t%rbp\n\tsubq\t$32, %rsp\n\t{disp32} movl\t$1, -4(%rbp)\n\taddq\t$8, %rsp\n\tcall\trest\n" +
		"\t{disp32} leaq\t0(%rsp), %rax\n\t{disp32} vmovups\t%ymm0, 32(%rsp)\n" +
		"\tleave\n\tret\n\t.size\trun, .-run\nother:\n\tmovl\t$1, -4(%rbp)\n"
	for _, n := range [][2]string{{"run", "run"}, {"_ZN12_GLOBAL__N_1L3runEv", "_ZN12_GLOBAL__N_13runEv"}} {
		got := Loosen(strings.ReplaceAll(asm, "run", n[0]), n[1])
		if got != strings.ReplaceAll(want, "run", n[0]) {
			t.Errorf("%s", got)
		}
	}
}

func TestCommon(t *testing.T) {
	for _, c := range [][3]string{
		{"abcabba", "cbabac", "baba"},
		{"abc", "abc", "abc"},
		{"abc", "xyz", ""},
		{"", "abc", ""},
		{"loop", "xloxop", "loop"},
	} {
		x, y := strings.Split(c[0], ""), strings.Split(c[1], "")
		if c[0] == "" {
			x = nil
		}
		got, last := "", len(y)
		err := common(x, y, func(i, j int) {
			if j >= last || x[i] != y[j] {
				t.Errorf("%s and %s: pairs %d and %d", c[0], c[1], i, j)
			}
			got, last = x[i]+got, j
		})
		if err != nil || len(got) != len(c[2]) {
			t.Errorf("%s and %s have %q in common, want %q (%v)", c[0], c[1], got, c[2], err)
		}
	}
}
