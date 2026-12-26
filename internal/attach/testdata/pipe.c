// A program whose maps name a pipe where a library was.
#include <fcntl.h>
#include <stdio.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

int main(int argc, char **argv) {
	int f = open(argv[1], O_RDONLY);
	if (argc < 3 || mmap(0, 4096, PROT_READ, MAP_PRIVATE, f, 0) == MAP_FAILED) return 1;
	if (unlink(argv[1]) || mkfifo(argv[2], 0666)) return 1;
	puts("ready");
	fflush(stdout);
	for (;;) sleep(1);
}
