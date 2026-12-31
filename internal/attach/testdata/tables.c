// A program with an unwind table that takes hcc long to read, for each of many calls.
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

void spin(void **stack);
__asm__(".text\n.globl spin\n.type spin,@function\nspin:\n.cfi_startproc\n"
	".rept 500000\n.cfi_escape 0x2e,0\n.endr\n"
	"mov %rdi,%rsp\n1: pause\njmp 1b\nnop\n.cfi_endproc\n");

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
