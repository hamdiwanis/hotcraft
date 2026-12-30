#include <unistd.h>

int main(int argc, char **argv) {
	(void)argc;
	usleep(200);
	execl(argv[2], argv[2], argv[2], argv[1], (char *)0);
	return 1;
}
