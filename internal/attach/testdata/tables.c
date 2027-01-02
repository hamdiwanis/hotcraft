// A program with an unwind table that takes hcc long to read, for each of many calls.
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

void spin(void **stack);
#ifdef __aarch64__
#define LOOP ".cfi_def_cfa sp,16\n.cfi_offset x30,-16\nmov sp,x0\n1: yield\nb 1b\nnop\n"
#else
#define LOOP "mov %rdi,%rsp\n1: pause\njmp 1b\nnop\n"
#endif
__asm__(".text\n.globl spin\n.type spin,%function\nspin:\n.cfi_startproc\n"
	".rept 500000\n.cfi_escape 0x2e,0\n.endr\n"
	LOOP ".cfi_endproc\n");

static void *run(void *p) {
	puts("ready");
	fflush(stdout);
	for (;;) sleep(1);
	return p;
}

int main(void) {
	static void *stack[20000];
	for (int i = 0; i < 20000; i++) stack[i] = (char *)spin + 4;
	pthread_t t;
	pthread_create(&t, 0, run, 0);
	spin(stack);
}
