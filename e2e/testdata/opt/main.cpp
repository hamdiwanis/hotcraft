#include "work.h"
#include <cstdio>
#include <cstring>
#include <thread>
#include <unistd.h>

int main(int argc, char **argv) {
	if (argc > 1 && !strcmp(argv[1], "busy")) std::thread(busy).detach();
	if (argc > 1 && !strcmp(argv[1], "often")) std::thread(often).detach();
	if (argc > 1 && !strcmp(argv[1], "holds")) std::thread(holds, argc).detach();
	for (int tick = 1; tick < 100000; tick++) {
		printf("tick=%d pid=%d ", tick, (int)getpid());
		work(tick);
		fflush(stdout);
		usleep(5000);
	}
}
