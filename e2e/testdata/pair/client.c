#include "proto.h"
#include <arpa/inet.h>
#include <signal.h>
#include <stdlib.h>
#include <sys/socket.h>
#include <unistd.h>

static struct view view = {80};

static void leave(int sig) { _exit(sig == SIGUSR1 ? 3 : 0); }

static int greet(void) {
	struct sockaddr_in a = {.sin_family = AF_INET, .sin_addr.s_addr = htonl(INADDR_LOOPBACK)};
	int port = 0;
	FILE *f = fopen("port", "r");
	if (!f) return -1;
	if (fscanf(f, "%d", &port) != 1) port = 0;
	fclose(f);
	a.sin_port = htons(port);
	int fd = socket(AF_INET, SOCK_STREAM, 0);
	if (!connect(fd, (struct sockaddr *)&a, sizeof a)) return fd;
	close(fd);
	return -1;
}

static int width(void) { return view.width; }

int main(int argc, char **argv) {
	const char *name = argc > 2 ? argv[2] : "client";
	if (argc > 1 && chdir(argv[1])) return 1;
	signal(SIGPIPE, SIG_IGN);
	signal(SIGUSR1, leave);
	signal(SIGUSR2, leave);
	int fd = -1, peer = 0, got = 0;
	for (int n = 1;; n++, usleep(10000)) {
		if (fd < 0) fd = greet();
		struct message m = {version(), n};
		if (fd >= 0 && (write(fd, &m, sizeof m) != sizeof m || read(fd, &m, sizeof m) != sizeof m)) {
			close(fd);
			fd = -1;
		} else if (fd >= 0) {
			peer = m.version;
			got = m.n;
		}
		printf("name=%s pid=%d n=%d version=%d twice=%d peer=%d got=%d width=%d t=%ld\n", name, (int)getpid(), n, version(), twice(21), peer, got, width(), now());
		fflush(stdout);
	}
}
