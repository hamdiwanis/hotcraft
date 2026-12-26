// Programs that must not be touched, one for each argument.
#define _GNU_SOURCE
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/prctl.h>
#include <unistd.h>

static void forever(int s) {
	(void)s;
	puts("ready");
	fflush(stdout);
	for (;;) usleep(1000);
}

int main(int argc, char **argv) {
	if (argc > 1 && !strcmp(argv[1], "filter")) {
		struct sock_filter all[] = {BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
		struct sock_fprog prog = {1, all};
		prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
		if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog)) return 1;
	} else if (argc > 1 && !strcmp(argv[1], "handler")) {
		signal(SIGUSR1, forever);
		raise(SIGUSR1);
	} else if (argc > 1 && !strcmp(argv[1], "vfork")) {
		pid_t me = getpid();
		puts("ready");
		fflush(stdout);
		if (!vfork()) {
			while (getppid() == me) usleep(1000);
			_exit(0);
		}
	}
	forever(0);
}
