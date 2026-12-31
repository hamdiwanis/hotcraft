#include "work.h"
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <fcntl.h>
#include <pthread.h>
#include <sys/select.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>

static long now() {
	timespec t;
	clock_gettime(CLOCK_REALTIME, &t);
	return t.tv_sec * 1000L + t.tv_nsec / 1000000;
}

static volatile sig_atomic_t more;

static void print(const char *name, int n) {
	char line[200];
	int l = left(), r = right();
	int len = snprintf(line, sizeof line, "name=%s pid=%d n=%d left=%d right=%d thrown=%d t=%ld\n", name, (int)getpid(), n, l, r, thrown(), now());
	if (write(1, line, len) != len) _exit(1);
}

static void work(const char *name) {
	for (int n = 1;; n++) {
		print(name, n);
		usleep(10000);
	}
}

static void start(const char *name) {
	if (fork()) return;
	signal(SIGUSR1, SIG_DFL);
	if (getenv("RESET"))
		for (int s = 1; s < 65; s++) signal(s, SIG_DFL);
	if (getenv("CLOSE"))
		for (int fd = 3; fd < 4096; fd++) close(fd);
	if (!strcmp(name, "outer")) start("inner");
	if (getenv("ENDED")) {
		std::thread(work, name).detach();
		pthread_exit(nullptr);
	}
	work(name);
}

// Short-lived forks, as for a snapshot in the background.
static int short_fork(int *slowest) {
	timespec a, b;
	clock_gettime(CLOCK_MONOTONIC, &a);
	pid_t pid = fork();
	if (!pid) {
		close(0);
		if (open("/dev/null", O_RDONLY) != 0) _exit(2);
		int l = left();
		if (l > right()) _exit(3);
		if (l % 3 == 0) execl("/bin/true", "true", (char *)0);
		if (l % 3 == 1) usleep(3000);
		_exit(0);
	}
	int status = -1;
	waitpid(pid, &status, 0);
	clock_gettime(CLOCK_MONOTONIC, &b);
	int ms = (int)((b.tv_sec - a.tv_sec) * 1000 + (b.tv_nsec - a.tv_nsec) / 1000000);
	if (ms > *slowest) *slowest = ms;
	return status;
}

static int run(int argc, char **argv) {
	const char *mode = argc > 1 ? argv[1] : "";
	if (!strcmp(mode, "helper")) work("helper");
	if (!strcmp(mode, "short")) {
		int bad = 0, slowest = 0;
		for (int n = 1;; n++) {
			if (int status = short_fork(&slowest)) bad = status;
			printf("n=%d pid=%d left=%d bad=%d slowest=%d\n", n, (int)getpid(), left(), bad, slowest);
			fflush(stdout);
		}
	}
	if (!strcmp(mode, "steady")) {
		signal(SIGCHLD, SIG_IGN);
		for (int n = 1;; n++) {
			if (!fork()) {
				usleep(100000);
				for (int i = 0; i < 20; i++, usleep(20000)) print("child", n);
				_exit(0);
			}
			usleep(15000);
		}
	}
	if (!strcmp(mode, "exec") && !fork()) execl(argv[0], argv[0], "helper", (char *)0);
	if (!strcmp(mode, "workers")) {
		start("one");
		start("two");
		start("outer");
	}
	signal(SIGUSR1, [](int) { more = 1; });
	for (int n = 1;; n++) {
		if (more) {
			more = 0;
			start("late");
		}
		print("main", n);
		usleep(10000);
	}
}

int main(int argc, char **argv) {
	if (!getenv("ENDED")) return run(argc, argv);
	std::thread(run, argc, argv).detach();
	pthread_exit(nullptr);
}
