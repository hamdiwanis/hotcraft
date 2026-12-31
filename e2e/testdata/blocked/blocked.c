// A program whose threads wait in every common way. Patching it must not be
// noticeable: no call may return early, no signal may get lost.
#define _GNU_SOURCE
#include <errno.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>
#ifdef __linux__
#include <semaphore.h>
#include <sys/epoll.h>
#include <sys/ipc.h>
#include <sys/sem.h>
#endif

#define COUNT(n) __atomic_add_fetch(&(n), 1, __ATOMIC_SEQ_CST)
#define GET(n) __atomic_load_n(&(n), __ATOMIC_SEQ_CST)

static int n_poll, n_select, n_sleep, n_read, n_epoll, n_sem, n_sigwait, n_recv, n_semop, n_early;
static int sent, got, churned, acks, stuck;

int value(void) { return 1; }

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return (double)t.tv_sec + (double)t.tv_nsec / 1e9;
}

// Each of these waits far longer than the test runs.
static void *w_poll(void *a) { for (;;) if (poll(0, 0, 1000000) <= 0) COUNT(n_poll); return a; }
static void *w_select(void *a) { for (;;) { struct timeval t = {1000, 0}; if (select(0, 0, 0, 0, &t) <= 0) COUNT(n_select); } return a; }
static void *w_sleep(void *a) { for (;;) { struct timespec t = {1000, 0}; nanosleep(&t, 0); COUNT(n_sleep); } return a; }
static void *w_read(void *a) { int p[2]; char c; if (pipe(p)) return a; for (;;) if (read(p[0], &c, 1) <= 0) COUNT(n_read); }
static void *w_recv(void *a) {
	int p[2];
	char c;
	struct timeval t = {1000, 0};
	if (socketpair(AF_UNIX, SOCK_STREAM, 0, p)) return a;
	setsockopt(p[0], SOL_SOCKET, SO_RCVTIMEO, &t, sizeof t);
	for (;;) if (recv(p[0], &c, 1, 0) <= 0) COUNT(n_recv);
}
static void *w_early(void *a) {
	for (;;) {
		double t = now();
		poll(0, 0, 200);
		if (now() - t < 0.199) COUNT(n_early);
	}
	return a;
}
static void *nothing(void *a) { return a; }
static void *w_churn(void *a) {
	for (;;) {
		pthread_t t[4];
		for (int i = 0; i < 4; i++) pthread_create(&t[i], 0, nothing, 0);
		for (int i = 0; i < 4; i++) pthread_join(t[i], 0);
		COUNT(churned);
	}
	return a;
}
#ifdef __linux__
static void *w_epoll(void *a) { int e = epoll_create1(0); struct epoll_event ev; for (;;) if (epoll_wait(e, &ev, 1, 1000000) <= 0) COUNT(n_epoll); return a; }
static void *w_sem(void *a) { static sem_t s; sem_init(&s, 0, 0); for (;;) if (sem_wait(&s)) COUNT(n_sem); return a; }
static void *w_sigwait(void *a) {
	sigset_t s;
	siginfo_t si;
	struct timespec t = {1000, 0};
	sigemptyset(&s);
	sigaddset(&s, SIGUSR2);
	pthread_sigmask(SIG_BLOCK, &s, 0);
	for (;;) if (sigtimedwait(&s, &si, &t) < 0) COUNT(n_sigwait);
	return a;
}
static void *w_semop(void *a) {
	int id = semget(IPC_PRIVATE, 1, 0600);
	struct sembuf op = {0, -1, 0};
	*(int *)a = id;
	for (;;) if (semop(id, &op, 1)) { if (errno == EIDRM || errno == EINVAL) return a; COUNT(n_semop); }
}
#endif

// macOS has no signals that are kept in a queue, so there the sender waits until
// the last one has arrived.
#ifdef __linux__
#define PLAIN (SIGRTMIN + 2)
#define FLAG (SIGRTMIN + 3)
#else
#define PLAIN SIGUSR1
#define FLAG SIGUSR2
#endif
// The way to wait for a signal without a race: it can only arrive inside
// epoll_pwait or sigsuspend, which then returns.
static volatile sig_atomic_t flag;
static void on_flag(int s) { (void)s; flag = 1; }
static void *w_pwait(void *a) {
	sigset_t open;
	pthread_sigmask(SIG_SETMASK, 0, &open);
	sigdelset(&open, FLAG);
#ifdef __linux__
	int e = epoll_create1(0);
	struct epoll_event ev;
#endif
	for (;;) {
#ifdef __linux__
		while (!flag) epoll_pwait(e, &ev, 1, 1000000, &open);
#else
		while (!flag) sigsuspend(&open);
#endif
		flag = 0;
		COUNT(acks);
	}
	return a;
}
static void *w_flagger(void *a) {
	for (;;) {
		int before = GET(acks);
		double t = now();
		pthread_kill(*(pthread_t *)a, FLAG);
		while (GET(acks) == before)
			if (now() - t > 2) {
				COUNT(stuck);
				break;
			}
		usleep(50);
	}
	return a;
}
static void on_rt(int s) { (void)s; COUNT(got); }
#ifdef __linux__
static void *w_signals(void *a) { int e = epoll_create1(0); struct epoll_event ev; for (;;) epoll_wait(e, &ev, 1, 1000000); return a; }
static void *w_sender(void *a) {
	union sigval v = {0};
	for (;;) {
		if (!pthread_sigqueue(*(pthread_t *)a, PLAIN, v)) COUNT(sent);
		usleep(1000);
	}
	return a;
}
#else
static void *w_signals(void *a) { for (;;) pause(); return a; }
static void *w_sender(void *a) {
	for (;;) {
		if (!pthread_kill(*(pthread_t *)a, PLAIN)) COUNT(sent);
		for (int i = 0; GET(got) < GET(sent) && i < 20000; i++) usleep(50);
		usleep(1000);
	}
	return a;
}
#endif

#ifdef __linux__
static int semid = -1;
static void cleanup(void) { if (semid >= 0) semctl(semid, 0, IPC_RMID); }
#endif

static int quit;
static void *report(void *a) {
	for (int tick = 1; !quit || tick <= quit; tick++) {
		int s = GET(sent);
		poll(0, 0, 20);
		int g = GET(got);
		printf("tick=%d value=%d poll=%d select=%d sleep=%d read=%d recv=%d epoll=%d sem=%d sigwait=%d semop=%d early=%d "
		       "lost=%d sent=%d churned=%d acks=%d stuck=%d\n",
		       tick, value(), GET(n_poll), GET(n_select), GET(n_sleep), GET(n_read), GET(n_recv), GET(n_epoll), GET(n_sem),
		       GET(n_sigwait), GET(n_semop), GET(n_early), s > g ? s - g : 0, s, GET(churned), GET(acks), GET(stuck));
		fflush(stdout);
	}
	return a;
}

int main(int argc, char **argv) {
	quit = argc > 1 ? atoi(argv[1]) : 0;
	void *(*all[])(void *) = {w_poll, w_select, w_sleep, w_read, w_recv, w_early, w_churn,
#ifdef __linux__
				  w_epoll, w_sem, w_sigwait,
#endif
	};
	pthread_t t;
	for (size_t i = 0; i < sizeof all / sizeof *all; i++) pthread_create(&t, 0, all[i], 0);
	static pthread_t receiver;
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = on_rt;
	sigaction(PLAIN, &sa, 0);
	pthread_create(&receiver, 0, w_signals, 0);
	pthread_create(&t, 0, w_sender, &receiver);
#ifdef __linux__
	pthread_create(&t, 0, w_semop, &semid);
	atexit(cleanup);
#endif
	static pthread_t waiter;
	sigset_t one;
	sigemptyset(&one);
	sigaddset(&one, FLAG);
	sa.sa_handler = on_flag;
	sigaction(FLAG, &sa, 0);
	pthread_sigmask(SIG_BLOCK, &one, 0);
	pthread_create(&waiter, 0, w_pwait, 0);
	pthread_sigmask(SIG_UNBLOCK, &one, 0);
	pthread_create(&t, 0, w_flagger, &waiter);
	if (argc > 2) { // the main thread ends, the program goes on
		pthread_create(&t, 0, report, 0);
		pthread_exit(0);
	}
	report(0);
	return 7;
}
