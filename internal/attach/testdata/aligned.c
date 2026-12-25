// Waits in a function that aligns its stack to 32 bytes, with the instructions
// and the unwind record that gcc makes for one that uses AVX.
#include <signal.h>
#include <sys/prctl.h>
#include <unistd.h>

static volatile sig_atomic_t stop;
static void on_term(int s) { (void)s; stop = 1; }

int aligned(int (*wait)(useconds_t), useconds_t us);
__asm__(".globl aligned\n"
	"aligned:\n"
	".cfi_startproc\n"
	"lea 8(%rsp), %r10\n .cfi_def_cfa %r10, 0\n"
	"and $-32, %rsp\n"
	"push -8(%r10)\n"
	"push %rbp\n mov %rsp, %rbp\n .cfi_escape 0x10, 6, 2, 0x76, 0\n"
	"push %rbx\n push %r10\n .cfi_escape 0xf, 3, 0x76, 0x70, 6\n .cfi_escape 0x10, 3, 2, 0x76, 0x78\n"
	"mov %rdi, %rax\n mov %esi, %edi\n xor %ebx, %ebx\n"
	"sub $16, %rsp\n"
	"call *%rax\n"
	"add $16, %rsp\n"
	"pop %r10\n .cfi_def_cfa %r10, 0\n"
	"pop %rbx\n pop %rbp\n"
	"lea -8(%r10), %rsp\n .cfi_def_cfa %rsp, 8\n"
	"ret\n"
	".cfi_endproc\n");

int main(void) {
	signal(SIGTERM, on_term);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0);
	while (!stop) aligned(usleep, 5000);
	return 0;
}
