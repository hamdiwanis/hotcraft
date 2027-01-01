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
		{"arm64 with registers", Plan{Target: &Func{fp: -48, arm: true}, Back: []Register{{19, -32}, {64 + 9, -24}}}, -0x40,
			// mov w17, 1; ldr x16, flag; str w17, [x16]; ldr x19, [x29, 16]; ldr d9, [x29, 24]; sub sp, x29, 16; ldr x16, to; br x16
			"31008052 30010058 110200b9 b30b40f9 a90f40fd b00340d1 1f4200d1 b0000058 00021fd6 00000000 0008010000000000 4023010000000000"},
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

func TestLoosenArm64(t *testing.T) {
	const start = "\t.type\trun, %function\nrun:\n.LFB0:\n\t.cfi_startproc\n"
	const asm = start + "\tstp\tx29, x30, [sp, -288]!\n\t.cfi_def_cfa_offset 288\n\t.cfi_offset 29, -288\n\t.cfi_offset 30, -280\n\tmov\tx29, sp\n" +
		"\tstr\tw0, [sp, 28]\n\tldp\tq0, q1, [sp, 32]\n\tldr\tw0, [x1, x0, lsl 2]\n\tadd\tx1, sp, 8192\n\tadd\tx1, x1, 20\n\tmov\tx2, sp\n" +
		"#APP\n\tldr\tw3, [sp, 28]\n#NO_APP\n" +
		"\tldp\tx29, x30, [sp], 288\n\t.cfi_restore 30\n\t.cfi_restore 29\n\t.cfi_def_cfa_offset 0\n\thint\t29 // autiasp\n\t.cfi_negate_ra_state\n\tret\n" +
		"\t.cfi_endproc\n\t.size\trun, .-run\nother:\n\tstr\tw0, [sp, 28]\n"
	const want = start + "\t.cfi_escape 0x0c, 0x1d, 0xa0, 0x82, 0x80, 0x00, 0x10, 0x1d, 0x02, 0x8d, 0x00, 0x10, 0x1e, 0x02, 0x8d, 0x08\n" +
		"\tstp\tx29, x30, [sp, -288]!\n\tmov\tx29, sp\n" +
		"\tadd\tx16, sp, 0, lsl 12\n\tadd\tx16, x16, 28\n\tstr\tw0, [x16]\n\tadd\tx16, sp, 0, lsl 12\n\tadd\tx16, x16, 32\n\tldp\tq0, q1, [x16]\n" +
		"\tldr\tw0, [x1, x0, lsl 2]\n\tadd\tx1, sp, 2, lsl 12\n\tadd\tx1, x1, 20\n\tadd\tx2, sp, 0, lsl 12\n\tadd\tx2, x2, 0\n" +
		"#APP\n\tldr\tw3, [sp, 28]\n#NO_APP\n" +
		"\t.cfi_remember_state\n\tadd\tx16, x29, 0, lsl 12\n\tadd\tx16, x16, 288\n\tldp\tx29, x30, [x29]\n\t.cfi_def_cfa 16, 0\n\t.cfi_restore 29\n\t.cfi_restore 30\n" +
		"\tmov\tsp, x16\n\t.cfi_def_cfa 31, 0\n\thint\t29 // autiasp\n\t.cfi_negate_ra_state\n\tret\n\t.cfi_restore_state\n" +
		"\t.cfi_endproc\n\t.size\trun, .-run\nother:\n\tstr\tw0, [sp, 28]\n"
	if got := Loosen(asm, "run"); got != want {
		t.Errorf("%s", got)
	}
	for _, no := range []string{
		strings.Replace(asm, "mov\tx2, sp", "mov\tx16, x2", 1),                    // it has a value of its own in x16
		strings.Replace(asm, "\tret\n", "\tbr\tx1\n\tret\n", 1),                   // it ends in another way
		strings.ReplaceAll(asm, "\t.cfi_offset 29, -288\n", ""),                   // it has no frame pointer
		strings.Replace(asm, "\thint\t29", "\tldr\tx19, [sp, 16]\n\thint\t29", 1), // it saved a register
	} {
		if Loosen(no, "run") != no {
			t.Errorf("changed:\n%s", no)
		}
	}
	fde := append([]byte("the start of it"), callers(288)...)
	(&Func{gnu: true, fp: -5000, moved: []shift{{}}}).Unwind(fde)
	if want := append([]byte("the start of it"), callers(5000)...); string(fde) != string(want) {
		t.Errorf("unwind information % x, want % x", fde, want)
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
