// Forks at each SIGUSR1 and says the child's process id. The children end with it.
#include <signal.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <unistd.h>

static volatile sig_atomic_t stop, want;
static void on_term(int s) { (void)s; stop = 1; }
static void on_usr1(int s) { (void)s; want = 1; }

int main(void) {
	signal(SIGTERM, on_term);
	signal(SIGUSR1, on_usr1);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0);
	puts("ready");
	fflush(stdout);
	while (!stop) {
		usleep(1000);
		if (!want) continue;
		want = 0;
		pid_t child = fork();
		if (!child) {
			prctl(PR_SET_PDEATHSIG, SIGKILL);
			prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0);
			continue;
		}
		printf("%d\n", child);
		fflush(stdout);
	}
	return 0;
}
