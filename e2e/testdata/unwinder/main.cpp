#include <cstdio>
#include <stdexcept>
#include <string>
#include <unistd.h>

#ifdef RECORDS
extern "C" int records(), records_wrong();
#else
static int records() { return 0; }
static int records_wrong() { return 0; }
#endif

int risky(int x) {
	if (x > 1000) throw std::runtime_error("no");
	return x;
}

int caught(int x) {
	try {
		return risky(x);
	} catch (const std::runtime_error &) {
		return -1;
	}
}

int main(int argc, char **argv) {
	setvbuf(stdout, nullptr, _IOLBF, 0);
	std::string stop = std::string(argv[1]) + "/stop";
	for (int tick = 0; access(stop.c_str(), F_OK); tick++) {
		printf("tick=%d caught=%d entries=%d wrong=%d\n", tick, caught(5), records(), records_wrong());
		usleep(20000);
	}
}
