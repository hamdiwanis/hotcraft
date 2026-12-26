package x86

import (
	"bufio"
	"debug/elf"
	"encoding/hex"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func code(t *testing.T, text string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(text, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		code string
		want Inst
	}{
		{"c3", Inst{Len: 1, Kind: Return}},
		{"f3c3", Inst{Len: 2, Kind: Return}},
		{"f390", Inst{Len: 2}},
		{"f30f1efa", Inst{Len: 4}},
		{"6690", Inst{Len: 2, Kind: Nop}},
		{"66662e0f1f840000000000", Inst{Len: 11, Kind: Nop}},
		{"ebfe", Inst{Len: 2, Kind: Jump, Rel: -2}},
		{"e9fbffffff", Inst{Len: 5, Kind: Jump, Rel: -5}},
		{"7510", Inst{Len: 2, Kind: JumpIf, Rel: 16, Cond: 5}},
		{"0f8510000000", Inst{Len: 6, Kind: JumpIf, Rel: 16, Cond: 5}},
		{"e800000000", Inst{Len: 5, Kind: Call}},
		{"666648e800000000", Inst{Len: 8, Kind: Call}},
		{"ffd0", Inst{Len: 2, Kind: CallAny}},
		{"ff1510000000", Inst{Len: 6, Kind: CallAny, Disp: 2}},
		{"3effe0", Inst{Len: 3, Kind: JumpAny}},
		{"803d0000000000", Inst{Len: 7, Disp: 2, Imm: 1}},              // cmpb $0, x(%rip)
		{"66c70500000000ffff", Inst{Len: 9, Disp: 3, Imm: 2}},          // movw $-1, x(%rip)
		{"48c70500000000ffffffff", Inst{Len: 11, Disp: 3, Imm: 4}},     // movq $-1, x(%rip)
		{"660f70050000000000", Inst{Len: 9, Disp: 4, Imm: 1}},          // pshufd $0, x(%rip), %xmm0
		{"48b80000000000000000", Inst{Len: 10, Imm: 8}},                // movabs
		{"64488b042528000000", Inst{Len: 9}},                           // mov %fs:0x28, %rax
		{"c5f877", Inst{Len: 3}},                                       // vzeroupper
		{"c4e37d18050000000001", Inst{Len: 10, Disp: 5, Imm: 1}},       // vinsertf128
		{"62f17c4828058000000000", Inst{Len: 10, Disp: 6}},             // vmovaps (evex)
		{"f7c100000000", Inst{Len: 6, Imm: 4}}, {"f7d1", Inst{Len: 2}}, // test, not

		{"4890", Inst{Len: 2, Kind: Nop}}, {"4190", Inst{Len: 2}}, // xchg %rax, %rax and %eax, %r8d

		{"83c003", Inst{Len: 3, Imm: 1, Sum: true}},                          // add $3, %eax
		{"4881e900010000", Inst{Len: 7, Imm: 4, Sum: true}},                  // sub $256, %rcx
		{"48c1e004", Inst{Len: 4, Imm: 1, Sum: true}},                        // shl $4, %rax
		{"83f803", Inst{Len: 3, Imm: 1}}, {"834508ff", Inst{Len: 4, Imm: 1}}, // cmp $3, %eax; addl $-1, 8(%rbp)
		{"8b4008", Inst{Len: 3, Off: 8}}, {"8b45f8", Inst{Len: 3}}, // mov 8(%rax), %eax and -8(%rbp), %eax
		{"8b442408", Inst{Len: 4}}, {"418b45f8", Inst{Len: 4, Off: -8}}, // mov 8(%rsp), %eax and -8(%r13), %eax
		{"8b80c4000000", Inst{Len: 6, Off: 196}},                     // mov 196(%rax), %eax
		{"8b048500104000", Inst{Len: 7, Off: 0x401000}},              // mov 0x401000(,%rax,4), %eax
		{"62f11505588001000000", Inst{Len: 10, Off: 1}},              // vaddph (evex map 5)
		{"d51055", Inst{Len: 3}},                                     // push %r21
		{"d51090", Inst{Len: 3}},                                     // xchg %eax, %r16d
		{"d5488b0510000000", Inst{Len: 8, Disp: 4}},                  // mov x(%rip), %r16
		{"d518c70500000000ffffffff", Inst{Len: 12, Disp: 4, Imm: 4}}, // movq $-1, x(%rip)
		{"d519ffd0", Inst{Len: 4, Kind: CallAny}},                    // call *%r24
		{"d5c0c4c001", Inst{Len: 5, Imm: 1}},                         // pinsrw $1, %r16d, %mm0
	} {
		if got, ok := Decode(code(t, c.code)); !ok || got != c.want {
			t.Errorf("%s: %+v %v, want %+v", c.code, got, ok, c.want)
		}
	}
	if _, ok := Decode([]byte{0xe9, 0, 0}); ok {
		t.Error("an instruction that is cut off")
	}
}

func TestLengths(t *testing.T) {
	for _, in := range []string{
		"55", "41 54", "f3 0f 1e fa", "48 89 e5", "48 83 ec 10", "48 81 ec 80 00 00 00", "48 89 7d f8", "89 bd 6c ff ff ff",
		"f3 0f 11 45 fc", "f2 0f 11 04 24", "66 0f d6 44 24 08", "66 0f ef c0", "0f b6 45 fb", "0f 29 85 70 ff ff ff",
		"8b 05 10 20 00 00", "48 8d 05 10 20 00 00", "c7 45 fc 01 00 00 00", "66 c7 45 fc 01 00", "c6 05 10 20 00 00 01",
		"48 c7 05 10 20 00 00 01 00 00 00", "48 b8 01 02 03 04 05 06 07 08", "b8 01 00 00 00", "66 b8 01 00", "31 c0", "84 c0",
		"74 05", "0f 84 10 00 00 00", "eb fe", "e8 10 00 00 00", "66 66 48 e8 10 00 00 00", "f2 e9 10 00 00 00", "c3", "f3 c3", "c2 08 00",
		"f6 45 fc 01", "f6 5d fc", "f7 45 fc 01 00 00 00", "f7 7d fc", "f7 c7 01 00 00 00", "66 2e 0f 1f 84 00 00 00 00 00",
		"64 48 8b 04 25 28 00 00 00", "48 a1 01 02 03 04 05 06 07 08", "0f ba e0 07", "66 0f 3a 0f c1 08", "66 0f 38 00 c1", "d9 6d fe",
		"c5 fa 11 45 fc", "c4 e3 7d 19 45 f0 01", "c5 f8 77", "62 f1 7c 48 29 45 f0", "f0 48 0f b1 0f", "c8 10 00 00", "68 01 00 00 00", "6a 01",
		"62 f4 7c 08 81 c0 00 01 00 00", "62 f4 7d 08 81 c0 00 01", "62 f4 fd 08 81 c0 00 01 00 00", "62 f4 7c 08 83 c0 01", // add, with 4, 2 and 8 bytes
		"62 f4 7c 08 f7 c0 00 01 00 00", "62 f4 7c 08 f7 d8", "62 f4 7c 08 24 c8 03", "62 f4 7c 08 8f c0", // ctest, neg, shld, pop2
	} {
		b := code(t, in)
		if in2, ok := Decode(append(b, 0x90, 0x90)); !ok || in2.Len != len(b) {
			t.Errorf("%s: length %d, %v", in, in2.Len, ok)
		}
		if _, ok := Decode(b[:len(b)-1]); ok && len(b) > 1 {
			t.Errorf("%s: cut off, but known", in)
		}
	}
	for _, in := range []string{"06", "0f 04", "82 00 00", "48 66 90", "d5 00 f3 90", "d5 00 e8 00 00 00 00", "d5 80 84 00 00 00 00", "d5 00 a1 00 00 00 00 00 00 00 00", "62 f4 7c 08 77 c0", "62 f7 7c 08 f8 c0 00 00 00 00"} {
		if _, ok := Decode(code(t, in)); ok {
			t.Errorf("%s is known", in)
		}
	}
}

// TestObjdump compares every instruction of this program and of a library
// with what objdump says.
func TestObjdump(t *testing.T) {
	if _, err := exec.LookPath("objdump"); err != nil {
		t.Skip("no objdump")
	}
	files := strings.Fields(os.Getenv("HOTCRAFT_OBJDUMP"))
	if len(files) == 0 {
		out, err := exec.Command("cc", "-print-file-name=libstdc++.so.6").Output()
		if err != nil {
			t.Skip(err)
		}
		files = []string{strings.TrimSpace(string(out))}
	}
	for _, f := range files {
		compare(t, f)
	}
}

func compare(t *testing.T, path string) {
	e, err := elf.Open(path)
	if err != nil || e.Machine != elf.EM_X86_64 {
		t.Skip("no x86-64 library: ", path)
	}
	defer e.Close()
	s := e.Section(".text")
	code, err := s.Data()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("objdump", "-d", "-j", ".text", "--insn-width=16", path)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	n, wrong := 0, 0
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		p := strings.Split(sc.Text(), "\t")
		if len(p) < 3 || strings.Contains(p[2], "(bad)") || strings.HasPrefix(p[2], ".byte") {
			continue
		}
		at, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(p[0]), ":"), 16, 64)
		if err != nil {
			continue
		}
		n++
		size := len(strings.Fields(p[1]))
		in, ok := Decode(code[at-s.Addr:])
		jump := strings.HasPrefix(p[2], "j") && !strings.Contains(p[2], "*")
		if ok && in.Len == size && jump == (in.Kind == Jump || in.Kind == JumpIf) {
			if w := strings.Fields(p[2]); jump && len(w) > 1 && !strings.Contains(w[0], ",") {
				if to, err := strconv.ParseUint(w[1], 16, 64); err == nil && to != at+uint64(int64(in.Len)+in.Rel) {
					t.Errorf("%s: jumps to %#x", sc.Text(), at+uint64(int64(in.Len)+in.Rel))
				}
			}
			continue
		}
		if wrong++; wrong <= 20 {
			t.Errorf("%s: %+v %v", sc.Text(), in, ok)
		}
	}
	cmd.Wait()
	if n < 1000 {
		t.Errorf("objdump listed only %d instructions", n)
	}
	t.Logf("%s: %d instructions, %d wrong", path, n, wrong)
}
