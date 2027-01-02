// Says how often the agent misses a function that catches exceptions all the time,
// and how often it can't tell.
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <unistd.h>

extern "C" void set_up(void);
extern "C" int glance(uint64_t id, uint64_t from, uint64_t to);

static volatile int one = 1, out;
__attribute__((noinline)) static void fails(int x) { throw x; }
__attribute__((noinline, section("__TEXT,__loop,regular,pure_instructions"))) static void *loop(void *) {
	for (;;) {
		for (int i = 0; i < 20; i++) {
			try {
				fails(one);
			} catch (int e) {
				out = e;
			}
		}
		usleep(1);
	}
}
extern char from __asm("section$start$__TEXT$__loop"), to __asm("section$end$__TEXT$__loop");

int main() {
	set_up();
	pthread_t thread;
	uint64_t id;
	pthread_create(&thread, 0, loop, 0);
	pthread_threadid_np(thread, &id);
	while (!out) usleep(1000);
	int missed = 0, unsure = 0;
	for (int i = 0; i < 300000; i++) {
		int is = glance(id, (uintptr_t)&from, (uintptr_t)&to);
		missed += !is, unsure += is < 0;
	}
	printf("%d %d\n", missed, unsure);
}
