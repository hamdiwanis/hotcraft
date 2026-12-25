#include "proto.h"
#include <arpa/inet.h>
#include <poll.h>
#include <signal.h>
#include <stdlib.h>
#include <sys/socket.h>
#include <unistd.h>

static int answered, disagreed;

static int answer(int fd) {
	struct message m;
	if (read(fd, &m, sizeof m) != sizeof m) return -1;
	answered++;
	disagreed += m.version != version();
	m.version = version();
	m.n = twice(m.n);
	return write(fd, &m, sizeof m) == sizeof m ? 0 : -1;
}

static int serve(void) {
	struct sockaddr_in a = {.sin_family = AF_INET, .sin_addr.s_addr = htonl(INADDR_LOOPBACK)};
	socklen_t n = sizeof a;
	int fd = socket(AF_INET, SOCK_STREAM, 0);
	if (bind(fd, (struct sockaddr *)&a, n) || listen(fd, 9) || getsockname(fd, (struct sockaddr *)&a, &n)) exit(1);
	FILE *f = fopen("port.new", "w");
	fprintf(f, "%d\n", ntohs(a.sin_port));
	fclose(f);
	rename("port.new", "port");
	return fd;
}

int main(int argc, char **argv) {
	if (argc > 1 && chdir(argv[1])) return 1;
	signal(SIGPIPE, SIG_IGN);
	struct pollfd fds[9] = {{.fd = serve(), .events = POLLIN}};
	for (int n = 1;; n++) {
		for (long end = now() + 10; now() < end;) {
			if (poll(fds, 9, 5) <= 0) continue;
			for (int i = 1; i < 9; i++)
				if (fds[i].fd > 0 && fds[i].revents && answer(fds[i].fd)) {
					close(fds[i].fd);
					fds[i] = (struct pollfd){.fd = -1};
				}
			for (int i = 1; fds[0].revents && i < 9; i++)
				if (fds[i].fd <= 0) {
					fds[i] = (struct pollfd){.fd = accept(fds[0].fd, 0, 0), .events = POLLIN};
					break;
				}
		}
		printf("name=server pid=%d n=%d version=%d twice=%d answered=%d disagreed=%d t=%ld\n", (int)getpid(), n, version(), twice(21), answered, disagreed, now());
		fflush(stdout);
	}
}
