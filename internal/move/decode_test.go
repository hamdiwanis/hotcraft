package move

import (
	"encoding/hex"
	"fmt"
	"math/bits"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/x86/against"
)

// tell writes down what an instruction does.
func tell(in ins, arm bool) string {
	names := strings.Fields("rax rcx rdx rbx rsp rbp rsi rdi r8 r9 r10 r11 r12 r13 r14 r15")
	list := func(r regs) string {
		var out []string
		for g := r.g &^ flags; g != 0; g &= g - 1 {
			if n := bits.TrailingZeros64(g); arm {
				out = append(out, fmt.Sprint("x", n))
			} else {
				out = append(out, names[n])
			}
		}
		for v := r.v &^ x87.v; v != 0; v &= v - 1 {
			out = append(out, fmt.Sprint("v", bits.TrailingZeros64(v)))
		}
		if r.g&flags != 0 {
			out = append(out, "flags")
		}
		if r.v&x87.v != 0 {
			out = append(out, "x87")
		}
		return strings.Join(out, ",")
	}
	s := fmt.Sprintf("%d", in.n)
	if in.flow == call {
		s += " call"
	} else if !in.def.empty() {
		s += " " + list(in.def) + "="
	}
	if !in.use.empty() {
		s += " " + list(in.use)
	}
	if f := in.frame; f != nil {
		s += fmt.Sprintf(" %s[%d", map[bool]string{true: "sp", false: "fp"}[f.sp], f.off)
		if f.index {
			s += "+"
		}
		s += fmt.Sprintf("]%d %s", f.size, []string{"", "read", "write", "both", "address"}[f.access])
	}
	if in.flow != next && in.flow != call {
		s += " " + []string{"", "jump", "branch", "", "ret", "computed", "stop"}[in.flow]
		if in.to >= 0 {
			s += fmt.Sprint(" ", in.to)
		}
	}
	if in.odd {
		s += " odd"
	}
	return s
}

func testDecode(t *testing.T, table string, arm bool, decode func([]byte, int) (ins, error)) {
	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		f := strings.Split(line, "|")
		b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(f[0]), " ", ""))
		if err != nil {
			t.Fatal(line)
		}
		in, err := decode(b, 0)
		if got := tell(in, arm); err != nil || got != strings.TrimSpace(f[2]) {
			t.Errorf("%s: %s, want %s (%v)", strings.TrimSpace(f[1]), got, strings.TrimSpace(f[2]), err)
		}
	}
}

func TestDecodeX86(t *testing.T) {
	testDecode(t, `
55 | push %rbp | 1 rbp
4889e5 | mov %rsp,%rbp | 3 rbp= rsp sp[0]0 address
4883ec20 | sub $0x20,%rsp | 4 rsp,flags= rsp
897dec | mov %edi,-0x14(%rbp) | 3 rbp,rdi fp[-20]4 write
c745fc05000000 | movl $0x5,-0x4(%rbp) | 7 rbp fp[-4]4 write
8345fc01 | addl $0x1,-0x4(%rbp) | 4 flags= rbp fp[-4]4 both
837dfc09 | cmpl $0x9,-0x4(%rbp) | 4 flags= rbp fp[-4]4 read
807dff00 | cmpb $0x0,-0x1(%rbp) | 4 flags= rbp fp[-1]1 read
488d45e0 | lea -0x20(%rbp),%rax | 4 rax= rbp fp[-32]0 address
488b95f8ffffff | mov -0x8(%rbp),%rdx | 7 rdx= rbp fp[-8]8 read
8b5485d0 | mov -0x30(%rbp,%rax,4),%edx | 4 rdx= rax,rbp fp[-48+]4 read
8845eb | mov %al,-0x15(%rbp) | 3 rax,rbp fp[-21]1 write
0fb645ff | movzbl -0x1(%rbp),%eax | 4 rax= rbp fp[-1]1 read
f20f104df0 | movsd -0x10(%rbp),%xmm1 | 5 v1= rbp fp[-16]8 read
0f2945e0 | movaps %xmm0,-0x20(%rbp) | 4 rbp,v0 fp[-32]16 write
f20f2a45fc | cvtsi2sdl -0x4(%rbp),%xmm0 | 5 v0= rbp fp[-4]4 read
f20f2cc0 | cvttsd2si %xmm0,%eax | 4 rax= v0
660fefdb | pxor %xmm3,%xmm3 | 4 v3=
f20f5845f8 | addsd -0x8(%rbp),%xmm0 | 5 v0= rbp,v0 fp[-8]8 read
31c0 | xor %eax,%eax | 2 rax,flags=
486b45f81f | imul $0x1f,-0x8(%rbp),%rax | 5 rax,flags= rbp fp[-8]8 read
48890424 | mov %rax,(%rsp) | 4 rax,rsp sp[0]8 write
64488b042528000000 | mov %fs:0x28,%rax | 9 rax=
99 | cltd | 1 rdx= rax
f77df8 | idivl -0x8(%rbp) | 3 rax,rdx,flags= rax,rdx,rbp fp[-8]4 read
f348ab | rep stos %rax,%es:(%rdi) | 3 rcx,rdi= rax,rcx,rdi
0f9fc0 | setg %al | 3 rax= flags
480f44c1 | cmove %rcx,%rax | 4 rax= rax,rcx,flags
db6de0 | fldt -0x20(%rbp) | 3 x87= rbp fp[-32]10 read
db7de0 | fstpt -0x20(%rbp) | 3 rbp,x87 fp[-32]10 write
dec1 | faddp %st,%st(1) | 2 x87
f00fb155fc | lock cmpxchg %edx,-0x4(%rbp) | 5 rax,flags= rax,rdx,rbp fp[-4]4 both
660f73dd08 | psrldq $0x8,%xmm5 | 5 v5= v5
6a00 | push $0x0 | 2
5b | pop %rbx | 1 rbx=
62f17f287f45fd | vmovdqu8 %ymm0,-0x60(%rbp) | 7 rbp,v0 fp[-96]32 write
62f17f487f442401 | vmovdqu8 %zmm0,0x40(%rsp) | 8 rsp,v0 sp[64]64 write
62f17f487f842448000000 | vmovdqu8 %zmm0,0x48(%rsp) | 11 rsp,v0 sp[72]64 write
62f17f487f842440000000 | vmovdqu8 %zmm0,0x40(%rsp) | 11 rsp,v0 sp[64]64 write
62e1fe486f4dff | vmovdqu64 -0x40(%rbp),%zmm17 | 7 v17= rbp fp[-64]64 read
62e17c4828d1 | vmovaps %zmm1,%zmm18 | 6 v18= v1
62317c4828cb | vmovaps %zmm19,%zmm9 | 6 v9= v19
62e1fd086f64c502 | vmovdqa64 0x20(%rbp,%rax,8),%xmm20 | 8 v20= rax,rbp fp[32+]16 read
62e17e486f28 | vmovdqu32 (%rax),%zmm21 | 6 v21= rax
62f16c4858d9 | vaddps %zmm1,%zmm2,%zmm3 | 6 v3= v1,v2 odd
62f17c48111424 | vmovups %zmm2,(%rsp) | 7 rsp,v2 sp[0]64 write
c5fd7f45c0 | vmovdqa %ymm0,-0x40(%rbp) | 5 rbp,v0 fp[-64]32 write
c5fa104508 | vmovss 0x8(%rbp),%xmm0 | 5 v0= rbp fp[8]4 read
c5fa114598 | vmovss %xmm0,-0x68(%rbp) | 5 rbp,v0 fp[-104]4 write
c5ea10d9 | vmovss %xmm1,%xmm2,%xmm3 | 4 v3= v1,v2
c57b118d78ffffff | vmovsd %xmm9,-0x88(%rbp) | 8 rbp,v9 fp[-136]8 write
c5f811442410 | vmovups %xmm0,0x10(%rsp) | 6 rsp,v0 sp[16]16 write
c5fe7f442420 | vmovdqu %ymm0,0x20(%rsp) | 6 rsp,v0 sp[32]32 write
c5fd284c2440 | vmovapd 0x40(%rsp),%ymm1 | 6 v1= rsp sp[64]32 read
c5f258d0 | vaddss %xmm0,%xmm1,%xmm2 | 4 v2= v0,v1
c5fd585c2420 | vaddpd 0x20(%rsp),%ymm0,%ymm3 | 6 v3= rsp,v0 sp[32]32 read
c5f22a4d90 | vcvtsi2ssl -0x70(%rbp),%xmm1,%xmm1 | 5 v1= rbp fp[-112]4 read
c5fa2cc2 | vcvttss2si %xmm2,%eax | 4 rax= v2
c5fa5ad8 | vcvtss2sd %xmm0,%xmm0,%xmm3 | 4 v3= v0
c5fee655f0 | vcvtdq2pd -0x10(%rbp),%ymm2 | 5 v2= rbp fp[-16]16 read
c5f82fc1 | vcomiss %xmm1,%xmm0 | 4 flags= v0,v1
c5f9efc0 | vpxor %xmm0,%xmm0,%xmm0 | 4 v0=
c5e9efc1 | vpxor %xmm1,%xmm2,%xmm0 | 4 v0= v1,v2
c4e1f97edb | vmovq %xmm3,%rbx | 5 rbx= v3
c4e1f96ee3 | vmovq %rbx,%xmm4 | 5 v4= rbx
c5f96ee0 | vmovd %eax,%xmm4 | 4 v4= rax
c4e3f122c201 | vpinsrq $0x1,%rdx,%xmm1,%xmm0 | 6 v0= rdx,v1
c4e3f916ca01 | vpextrq $0x1,%xmm1,%rdx | 6 rdx= v1
c5f01655e8 | vmovhps -0x18(%rbp),%xmm1,%xmm2 | 5 v2= rbp,v1 fp[-24]8 read
c5fb12d1 | vmovddup %xmm1,%xmm2 | 4 v2= v1
c4e37d194de001 | vextractf128 $0x1,%ymm1,-0x20(%rbp) | 7 rbp,v1 fp[-32]16 write
c4e3751855e001 | vinsertf128 $0x1,-0x20(%rbp),%ymm1,%ymm2 | 7 v2= rbp,v1 fp[-32]16 read
c4e27d186dfc | vbroadcastss -0x4(%rbp),%ymm5 | 6 v5= rbp fp[-4]4 read
c4e27d2055e8 | vpmovsxbw -0x18(%rbp),%ymm2 | 6 v2= rbp fp[-24]16 read
c4e2f1b955f8 | vfmadd231sd -0x8(%rbp),%xmm1,%xmm2 | 6 v2= rbp,v1,v2 fp[-8]8 read
c4e26da8cb | vfmadd213ps %ymm3,%ymm2,%ymm1 | 5 v1= v1,v2,v3
c4e3710bd103 | vroundsd $0x3,%xmm1,%xmm1,%xmm2 | 6 v2= v1
c4e3714ac230 | vblendvps %xmm3,%xmm2,%xmm1,%xmm0 | 6 v0= v1,v2,v3
c5e972f103 | vpslld $0x3,%xmm1,%xmm2 | 5 v2= v1
c5fb51c8 | vsqrtsd %xmm0,%xmm0,%xmm1 | 4 v1= v0
c4e27917d1 | vptest %xmm1,%xmm2 | 5 flags= v1,v2
c5f970d101 | vpshufd $0x1,%xmm1,%xmm2 | 5 v2= v1
c4e26d8e4dc0 | vpmaskmovd %ymm1,%ymm2,-0x40(%rbp) | 6 rbp fp[-64]0 read odd
c5f877 | vzeroupper | 3
c4e271f745fc | shlx %ecx,-0x4(%rbp),%eax | 6 rax= rcx,rbp fp[-4]4 read
c4e2f2f7c2 | sarx %rcx,%rdx,%rax | 5 rax= rcx,rdx
c4e2e8f2c1 | andn %rcx,%rdx,%rax | 5 rax,flags= rcx,rdx
c4e270f5c2 | bzhi %ecx,%edx,%eax | 5 rax,flags= rcx,rdx
c4e2fbf6d9 | mulx %rcx,%rax,%rbx | 5 rax,rbx= rcx,rdx
c4e37bf0d103 | rorx $0x3,%ecx,%edx | 6 rdx= rcx
c4e278f3c9 | blsr %ecx,%eax | 5 rax,flags= rcx
660f3a164df801 | pextrd $0x1,%xmm1,-0x8(%rbp) | 7 rbp,v1 fp[-8]4 write
660f3a22c801 | pinsrd $0x1,%eax,%xmm1 | 6 v1= rax,v1
660f3814d1 | blendvps %xmm0,%xmm1,%xmm2 | 5 v2= v0,v1,v2
660f3800d1 | pshufb %xmm1,%xmm2 | 5 v2= v1,v2
f30f10d1 | movss %xmm1,%xmm2 | 4 v2= v1,v2
4889e7 | mov %rsp,%rdi | 3 rdi= rsp sp[0]0 address
4989e0 | mov %rsp,%r8 | 3 r8= rsp sp[0]0 address
8b448430 | mov 0x30(%rsp,%rax,4),%eax | 4 rax= rax,rsp sp[48+]4 read
ffd2 | call *%rdx | 2 call rdx
ffe0 | jmp *%rax | 2 rax computed
c9 | leave | 1
c3 | ret | 1 ret
0f0b | ud2 | 2 stop
f30f1efa | endbr64 | 4
660f1f0400 | nopw (%rax,%rax,1) | 5
`, false, decodeX86)
}

func TestDecodeLengths(t *testing.T) {
	length := func(b []byte) (int, bool) {
		in, err := decodeX86(b, 0)
		return in.n, err == nil
	}
	if n, ok := length([]byte{0xca, 8, 0}); !ok || n != 3 { // no C library has a far return
		t.Errorf("lret $8 has %d bytes, %v", n, ok)
	}
	against.Libc(t, length)
}

func TestDecodeScaled(t *testing.T) {
	masked := []byte{0x62, 0xf1, 0x7f, 0x49, 0x7f, 0x45, 0xfc} // vmovdqu8 %zmm0,-0x100(%rbp){%k1}
	if in, err := decodeX86(masked, 0); err == nil {
		t.Errorf("%s, but how its offset is scaled isn't known", tell(in, false))
	}
}

func TestDecodeStackPointer(t *testing.T) {
	for _, c := range []struct {
		hex   string
		by    int64
		known bool
	}{
		{"4883ec08", -8, true},           // sub $0x8,%rsp
		{"488d6424f8", -8, true},         // lea -0x8(%rsp),%rsp
		{"488da42470000000", 0x70, true}, // lea 0x70(%rsp),%rsp
		{"488d65d8", 0, false},           // lea -0x28(%rbp),%rsp
		{"488d6404f8", 0, false},         // lea -0x8(%rsp,%rax,1),%rsp
		{"8d6424f8", 0, false},           // lea -0x8(%rsp),%esp
	} {
		code, _ := hex.DecodeString(c.hex)
		in, err := decodeX86(code, 0)
		if err != nil || in.sp != c.by || in.spSet == c.known || c.known && in.frame != nil {
			t.Errorf("%s: moves the stack pointer by %d, known: %v (%v)", c.hex, in.sp, !in.spSet, err)
		}
	}
}

func TestDecodeArm64(t *testing.T) {
	testDecode(t, `
fd7bbda9 | stp x29, x30, [sp, #-48]! | 4 x31= x29,x30,x31 sp[-48]16 write
fd030091 | mov x29, sp | 4 x29= x31 sp[0]0 address
f35301a9 | stp x19, x20, [sp, #16] | 4 x19,x20,x31 sp[16]16 write
ffc300d1 | sub sp, sp, #0x30 | 4 x31= x31
fd830091 | add x29, sp, #0x20 | 4 x29= x31 sp[32]0 address
a0c31eb8 | stur w0, [x29, #-20] | 4 x0,x29 fp[-20]4 write
e01f00b9 | str w0, [sp, #28] | 4 x0,x31 sp[28]4 write
a80f40f9 | ldr x8, [x29, #24] | 4 x8= x29 fp[24]8 read
e90b80b9 | ldrsw x9, [sp, #8] | 4 x9= x31 sp[8]4 read
e83f4039 | ldrb w8, [sp, #15] | 4 x8= x31 sp[15]1 read
a1e31f78 | sturh w1, [x29, #-2] | 4 x1,x29 fp[-2]2 write
e01740fd | ldr d0, [sp, #40] | 4 v0= x31 sp[40]8 read
e00702ad | stp q0, q1, [sp, #64] | 4 x31,v0,v1 sp[64]32 write
a0c300d1 | sub x0, x29, #0x30 | 4 x0= x29 fp[-48]0 address
e1074091 | add x1, sp, #0x1, lsl #12 | 4 x1= x31 sp[4096]0 address
287968b8 | ldr w8, [x9, x8, lsl #2] | 4 x8= x8,x9
e87b68b8 | ldr w8, [sp, x8, lsl #2] | 4 x8= x8,x31 sp[0+]0 read
00000090 | adrp x0, 0 | 4 x0=
08050011 | add w8, w8, #0x1 | 4 x8= x8
0801096b | subs w8, w8, w9 | 4 x8,flags= x8,x9
1f150071 | cmp w8, #0x5 | 4 flags= x8
e8d79f1a | cset w8, gt | 4 x8= flags
2000829a | csel x0, x1, x2, eq | 4 x0= x1,x2,flags
09d49052 | mov w9, #0x86a0 | 4 x9=
2900a072 | movk w9, #0x1, lsl #16 | 4 x9= x9
200c021b | madd w0, w1, w2, w3 | 4 x0= x1,x2,x3
200cc21a | sdiv w0, w1, w2 | 4 x0= x1,x2
207c4093 | sxtw x0, w1 | 4 x0= x1
200c1d33 | bfi w0, w1, #3, #4 | 4 x0= x0,x1
0001621e | scvtf d0, w8 | 4 v0= x8
0800781e | fcvtzs w8, d0 | 4 x8= v0
2028221e | fadd s0, s1, s2 | 4 v0= v1,v2
0020611e | fcmp d0, d1 | 4 flags= v0,v1
00102f1e | fmov s0, #1.500000000000000000e+00 | 4 v0=
00e4006f | movi v0.2d, #0x0 | 4 v0=
20fc5f88 | ldaxr w0, [x1] | 4 x0= x1
20fc0288 | stlxr w2, w0, [x1] | 4 x2= x0,x1,x2
220020b8 | ldadd w0, w2, [x1] | 4 x2= x0,x1,x2
fd7bc3a8 | ldp x29, x30, [sp], #48 | 4 x29,x30,x31= x31 sp[0]16 read
50000058 | ldr x16, a4 | 4 x16=
00013fd6 | blr x8 | 4 call x8
00021fd6 | br x16 | 4 x16 computed
c0035fd6 | ret | 4 x30 ret
200020d4 | brk #0x1 | 4 stop
1f2003d5 | nop | 4
6a000054 | b.ge c0 | 4 flags branch 12
400000b4 | cbz x0, c0 | 4 x0 branch 8
20001837 | tbnz w0, #3, c0 | 4 x0 branch 4
01000014 | b c4 | 4 jump 4
02000094 | bl cc | 4 call 
`, true, decodeArm64)
}
