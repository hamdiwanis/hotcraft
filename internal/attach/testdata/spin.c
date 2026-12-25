// Computes without calling anything, with a known value in every register and
// below the stack pointer. It ends with 1 if one of them changed, and with 0
// after SIGTERM.
#include <signal.h>
#include <stdint.h>
#include <string.h>
#include <sys/prctl.h>

static volatile sig_atomic_t stop;
static void on_term(int s) { (void)s; stop = 1; }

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

int main(void) {
	signal(SIGTERM, on_term);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0); // some systems let only a parent attach
	wide = __builtin_cpu_supports("avx") != 0;
	uint64_t in[96] = {0}, out[96] = {0};
	for (uint64_t seed = 1; !stop; seed++) {
		for (uint64_t i = 0; i < 45; i++) in[i] = (seed * 64 + i) * 0x9e3779b97f4a7c15u;
		for (uint64_t i = 64; i < 96 && wide; i++) in[i] = ~in[i - 64];
		in[45] = in[32], in[46] = in[44], in[47] = (uint64_t)in;
		spin(in, out, 10000000);
		if (memcmp(in, out, sizeof in)) return 1;
	}
	return 0;
}
