// Says how often what hcc sees of a thread's CPU time changes, and its system time.
#include "../lib/agent.c"
#include "../lib/crash.c"

static int input[2];
static void *reads(void *unused) {
	char c;
	while (read(input[0], &c, 1) != 1) {}
	return unused;
}
static void *naps(void *unused) {
	for (;;) usleep(2000);
	return unused;
}

int main(void) {
	void *(*what[2])(void *) = {reads, naps};
	uint64_t ids[2], ran[2] = {0}, spent[2] = {0};
	pthread_t threads[2];
	int changed[2] = {0}, system[2] = {0};
	if (pipe(input)) return 1;
	for (int i = 0; i < 2; i++) {
		pthread_create(&threads[i], 0, what[i], 0);
		pthread_threadid_np(threads[i], &ids[i]);
	}
	usleep(200000);
	for (int look = 0; look < 100; look++, usleep(30000)) {
		size_t end = stacks();
		for (uint64_t *t = frames; t < frames + end; t += 6 + t[5])
			for (int i = 0; i < 2; i++) {
				if (t[0] != ids[i]) continue;
				thread_basic_info_data_t used;
				mach_msg_type_number_t n = THREAD_BASIC_INFO_COUNT;
				thread_info(pthread_mach_thread_np(threads[i]), THREAD_BASIC_INFO, (thread_info_t)&used, &n);
				uint64_t now = (uint64_t)used.system_time.seconds * 1000000u + (uint64_t)used.system_time.microseconds;
				changed[i] += look && t[1] != ran[i], system[i] += look && now != spent[i];
				ran[i] = t[1], spent[i] = now;
				if (!t[1]) return 2;
			}
	}
	printf("%d %d %d %d\n", changed[0], changed[1], system[0], system[1]);
	return 0;
}
