// Computes without calling anything, with a known value in every register and, on
// x86-64, below the stack pointer. It ends with 1 if one of them changed, and with 0
// after SIGTERM. It says which vector registers it has.
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/prctl.h>

static volatile sig_atomic_t stop;
static void on_term(int s) { (void)s; stop = 1; }

#ifdef __aarch64__
#include <asm/hwcap.h>
#include <sys/auxv.h>

int spin(const uint64_t *in, uint64_t *out, uint64_t rounds);
#define NUMBERS "1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30"
#define VECTORS "0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31"
__asm__(".text\n .globl spin\n .type spin, %function\n"
	"spin:\n"
	".cfi_startproc\n"
	"stp x29, x30, [sp, #-176]!\n .cfi_def_cfa_offset 176\n .cfi_offset 29, -176\n .cfi_offset 30, -168\n"
	"stp x19, x20, [sp, #16]\n stp x21, x22, [sp, #32]\n stp x23, x24, [sp, #48]\n stp x25, x26, [sp, #64]\n stp x27, x28, [sp, #80]\n"
	"stp d8, d9, [sp, #96]\n stp d10, d11, [sp, #112]\n stp d12, d13, [sp, #128]\n stp d14, d15, [sp, #144]\n str x1, [sp, #160]\n"
	".irp n, " VECTORS "\n ldr q\\n, [x0, #16*\\n]\n .endr\n"
	".set at, 512\n"
	".irp n, " NUMBERS "\n ldr x\\n, [x0, #at]\n .set at, at + 8\n .endr\n"
	"1: subs x2, x2, #1\n b.ne 1b\n"
	"ldr x2, [sp, #160]\n"
	".irp n, " VECTORS "\n str q\\n, [x2, #16*\\n]\n .endr\n"
	".set at, 512\n"
	".irp n, " NUMBERS "\n str x\\n, [x2, #at]\n .set at, at + 8\n .endr\n"
	"str x0, [x2, #at]\n"
	"ldp x19, x20, [sp, #16]\n ldp x21, x22, [sp, #32]\n ldp x23, x24, [sp, #48]\n ldp x25, x26, [sp, #64]\n ldp x27, x28, [sp, #80]\n"
	"ldp d8, d9, [sp, #96]\n ldp d10, d11, [sp, #112]\n ldp d12, d13, [sp, #128]\n ldp d14, d15, [sp, #144]\n"
	"ldp x29, x30, [sp], #176\n .cfi_def_cfa_offset 0\n .cfi_restore 29\n .cfi_restore 30\n"
	"ret\n"
	".cfi_endproc\n");

static uint64_t values[2][32 * 32 + 64];

// SVE has up to 256 bytes in a vector, and a bit for each of them in a predicate.
__attribute__((noinline)) static int keeps(uint64_t seed) {
	for (uint64_t i = 0; i < 32 * 32 + 64; i++) values[0][i] = (seed * 2048 + i) * 0x9e3779b97f4a7c15u;
	memset(values[1], 0, sizeof values[1]);
	uint64_t rounds = 10000000, length = 0;
	const void *in = values[0], *in2 = values[0] + 1024;
	void *out = values[1], *out2 = values[1] + 1024;
	__asm__ volatile(
		".arch armv8-a+sve\n"
		"cntb %1\n"
		".irp n, 0, 1, 2, 3, 4, 5, 6, 7\n ldr z\\n, [%2, #\\n, mul vl]\n ldr z1\\n, [%2, #1\\n, mul vl]\n ldr z2\\n, [%2, #2\\n, mul vl]\n .endr\n"
		".irp n, 8, 9, 18, 19, 28, 29, 30, 31\n ldr z\\n, [%2, #\\n, mul vl]\n .endr\n"
		".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n ldr p\\n, [%3, #\\n, mul vl]\n .endr\n"
		"1: subs %0, %0, #1\n b.ne 1b\n"
		".irp n, 0, 1, 2, 3, 4, 5, 6, 7\n str z\\n, [%4, #\\n, mul vl]\n str z1\\n, [%4, #1\\n, mul vl]\n str z2\\n, [%4, #2\\n, mul vl]\n .endr\n"
		".irp n, 8, 9, 18, 19, 28, 29, 30, 31\n str z\\n, [%4, #\\n, mul vl]\n .endr\n"
		".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n str p\\n, [%5, #\\n, mul vl]\n .endr\n"
		: "+r"(rounds), "+r"(length) : "r"(in), "r"(in2), "r"(out), "r"(out2)
		: "memory", "cc", "v0", "v1", "v2", "v3", "v4", "v5", "v6", "v7", "v8", "v9", "v10", "v11", "v12", "v13", "v14", "v15", "v16", "v17", "v18", "v19", "v20", "v21", "v22", "v23", "v24", "v25", "v26", "v27", "v28", "v29", "v30", "v31");
	return !memcmp(in, out, 32 * length) && !memcmp(in2, out2, 2 * length);
}

int main(void) {
	int sve = (getauxval(AT_HWCAP) & HWCAP_SVE) != 0;
	puts(sve ? "sve" : "fp ");
	fflush(stdout);
	signal(SIGTERM, on_term);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0);
	uint64_t in[96] = {0}, out[96] = {0};
	for (uint64_t seed = 1; !stop; seed++) {
		for (uint64_t i = 0; i < 92; i++) in[i] = (seed * 128 + i) * 0x9e3779b97f4a7c15u;
		in[92] = (uint64_t)in;
		spin(in, out, 10000000);
		if (memcmp(in, out, sizeof in)) return 1;
		if (sve && !keeps(seed)) return 2;
	}
	return 0;
}
#else
int wide; // the CPU has the upper halves of ymm0 to ymm15
int spin(const uint64_t *in, uint64_t *out, uint64_t rounds);
__asm__(".text\n .globl spin\n"
	"spin:\n"
	".cfi_startproc\n"
	"push %rbp\n .cfi_def_cfa_offset 16\n .cfi_offset %rbp, -16\n"
	"push %rbx\n push %r12\n push %r13\n push %r14\n push %r15\n push %rsi\n .cfi_def_cfa_offset 64\n"
	"mov %rdx, %rax\n"
	".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n movdqu 16*\\n(%rdi), %xmm\\n\n .endr\n"
	"cmpl $0, wide(%rip)\n je 1f\n"
	".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n vinsertf128 $1, 512+16*\\n(%rdi), %ymm\\n, %ymm\\n\n .endr\n"
	"1:\n"
	".set at, 256\n"
	".irp r, rbx, rcx, rdx, rbp, rsi, r8, r9, r10, r11, r12, r13, r14, r15\n mov at(%rdi), %\\r\n .set at, at + 8\n .endr\n"
	"mov %rbx, -8(%rsp)\n mov %r15, -128(%rsp)\n"
	"1: dec %rax\n jnz 1b\n"
	"mov (%rsp), %rax\n"
	".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n movdqu %xmm\\n, 16*\\n(%rax)\n .endr\n"
	"cmpl $0, wide(%rip)\n je 1f\n"
	".irp n, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15\n vextractf128 $1, %ymm\\n, 512+16*\\n(%rax)\n .endr\n"
	"1:\n"
	".set at, 256\n"
	".irp r, rbx, rcx, rdx, rbp, rsi, r8, r9, r10, r11, r12, r13, r14, r15\n mov %\\r, at(%rax)\n .set at, at + 8\n .endr\n"
	"mov -8(%rsp), %rcx\n mov %rcx, at(%rax)\n mov -128(%rsp), %rcx\n mov %rcx, at+8(%rax)\n mov %rdi, at+16(%rax)\n"
	"pop %rsi\n pop %r15\n pop %r14\n pop %r13\n pop %r12\n pop %rbx\n pop %rbp\n .cfi_def_cfa_offset 8\n"
	"ret\n"
	".cfi_endproc\n");

typedef uint64_t vectors[32 * 8 + 7];

#define ALL "0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31"

__attribute__((noinline, target("avx512f,avx512bw"))) static void widest(const uint64_t *in, uint64_t *out, uint64_t rounds) {
	__asm__ volatile(
		".irp n, " ALL "\n vmovdqu64 64*\\n(%1), %%zmm\\n\n .endr\n"
		".irp n, 1, 2, 3, 4, 5, 6, 7\n kmovq 2048+8*\\n-8(%1), %%k\\n\n .endr\n"
		"1: dec %0\n jnz 1b\n"
		".irp n, " ALL "\n vmovdqu64 %%zmm\\n, 64*\\n(%2)\n .endr\n"
		".irp n, 1, 2, 3, 4, 5, 6, 7\n kmovq %%k\\n, 2048+8*\\n-8(%2)\n .endr\n"
		: "+r"(rounds) : "r"(in), "r"(out) : "memory", "cc", "xmm0", "xmm1", "xmm2", "xmm3", "xmm4", "xmm5", "xmm6", "xmm7", "xmm8", "xmm9", "xmm10", "xmm11", "xmm12", "xmm13", "xmm14", "xmm15", "xmm16", "xmm17", "xmm18", "xmm19", "xmm20", "xmm21", "xmm22", "xmm23", "xmm24",
		  "xmm25", "xmm26", "xmm27", "xmm28", "xmm29", "xmm30", "xmm31", "k1", "k2", "k3", "k4", "k5", "k6", "k7");
}

__attribute__((noinline)) static int keeps(uint64_t seed) {
	vectors in, out;
	for (uint64_t i = 0; i < sizeof in / 8; i++) in[i] = (seed * 512 + i) * 0x9e3779b97f4a7c15u;
	widest(in, out, 10000000);
	return !memcmp(in, out, sizeof in);
}

int main(void) {
	int avx512 = __builtin_cpu_supports("avx512bw");
	wide = __builtin_cpu_supports("avx") != 0;
	puts(avx512 ? "zmm" : wide ? "ymm" : "xmm");
	fflush(stdout);
	signal(SIGTERM, on_term);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0); // some systems let only a parent attach
	uint64_t in[96] = {0}, out[96] = {0};
	for (uint64_t seed = 1; !stop; seed++) {
		for (uint64_t i = 0; i < 45; i++) in[i] = (seed * 64 + i) * 0x9e3779b97f4a7c15u;
		for (uint64_t i = 64; i < 96 && wide; i++) in[i] = ~in[i - 64];
		in[45] = in[32], in[46] = in[44], in[47] = (uint64_t)in;
		spin(in, out, 10000000);
		if (memcmp(in, out, sizeof in)) return 1;
		if (avx512 && !keeps(seed)) return 2;
	}
	return 0;
}
#endif
