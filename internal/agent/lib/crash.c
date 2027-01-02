
// ---------------------------------------------------------------- crashes
//
// A thread that crashes reports where it was and waits, while the others go
// on. hotcraft tells it later where to go on, or lets it die of its signal.
// If hotcraft is gone, it dies at once.
#include <setjmp.h>
#ifdef __APPLE__
#include <libunwind.h>
#else
#include <unwind.h>
#endif

#define HALF 128

#if defined(__x86_64__)
enum { NREGS = 18, NSAVED = 6 }; // r8 to r15, rdi, rsi, rbp, rbx, rdx, rax, rcx, rsp, rip, flags
#else
enum { NREGS = 34, NSAVED = 19 }; // x0 to x30, sp, pc, flags
#endif

struct frame {
	uint64_t pc, sp, exact; // exact: pc is not a return address
	uint64_t saved[NSAVED]; // the registers a function keeps for its caller
	char name[56];		// of an exported function, "?" for other code, "" if it isn't code
};

struct crash {
	uint64_t slot, sig, code, addr, depth, nother, applied;
	uint64_t caught, thrown; // the exception it caught last, and how many no one caught yet, ~0 if unknown
	uint64_t regs[NREGS];
	uint64_t other[64]; // where the frames were that aren't below
	struct frame frames[2 * HALF]; // the innermost, then the outermost ones in a ring
};

struct target {
	uint64_t slot, regs[NREGS], vec[32], catches; // catches: to end first
};

enum { FREE, TAKEN, LOOKING, WAITING, TOLD, GOING, DYING };

// The memory of a slot stays for the next crash.
static struct slot {
	struct slot *next;
	uint64_t n;
	volatile int state;
	pthread_t thread;
	uint64_t low, high; // where the kernel put what it knows about the crash
	sigjmp_buf out;
	struct crash crash;
	struct target to;
} *slots;

static const int crash_signals[] = {SIGSEGV, SIGBUS, SIGILL, SIGFPE, SIGABRT, SIGTRAP, SIGSYS};
#define NSIGNALS (sizeof crash_signals / sizeof *crash_signals)

static volatile int connected;
static pid_t home;
static sigset_t first_mask;
static uint64_t spare_stack; // of the main thread, for signals
#define SPARE_SIZE (256 << 10)

// What the C++ library has for each thread.
struct exceptions {
	void *caught;
	unsigned thrown;
};
static struct exceptions *(*exceptions)(void);
static void (*end_catch)(void);

// LOST is where a walk ends that found a damaged stack.
#define LOST 1

// large_stack reports whether there is room to look around. The program
// may have a small one of its own for signals.
static int large_stack(void) {
	stack_t st;
	return !sigaltstack(0, &st) && (!(st.ss_flags & SS_ONSTACK) || st.ss_size >= 32 << 10);
}

// add_frame returns 0 when there is nothing more to see.
static struct frame *add_frame(struct crash *c, uint64_t pc, uint64_t sp, int exact) {
	static const uint64_t limit = 1u << 20;
	uint64_t n = c->depth;
	if (n) {
		struct frame *last = &c->frames[n <= HALF ? n - 1 : HALF + (n - 1 - HALF) % HALF];
		if (last->pc == LOST) return 0;
		if (!exact && (sp < last->sp || (sp == last->sp && pc == last->pc))) pc = LOST;
	}
	if (!pc || n == limit) return 0;
	struct frame *f = &c->frames[n < HALF ? n : HALF + (n - HALF) % HALF];
	if (n >= 2 * HALF) {
		size_t i = 0, max = sizeof c->other / sizeof *c->other;
		while (i < c->nother && i < max && c->other[i] != f->pc) i++;
		if (i == c->nother) c->nother++;
		if (i < max) c->other[i] = f->pc;
	}
	c->depth++;
	f->pc = pc;
	f->sp = sp;
	f->exact = (uint64_t)exact;
	f->name[0] = 0;
	return f;
}

static void name_frames(struct crash *c) {
	Dl_info d;
	for (uint64_t i = 0; i < c->depth && i < 2 * HALF; i++) {
		struct frame *f = &c->frames[i];
		if (dladdr((void *)(uintptr_t)(f->pc - !f->exact), &d)) strncpy(f->name, d.dli_sname ? d.dli_sname : "?", sizeof f->name - 1);
	}
}

#ifdef __APPLE__
static uint64_t *registers(ucontext_t *uc) { return (uint64_t *)&uc->uc_mcontext->__ss; }

static void climb_from(struct crash *c, ucontext_t *uc, int exact) {
	unw_context_t ctx;
	unw_cursor_t cur;
	unw_getcontext(&ctx);
	uint64_t *w = (uint64_t *)&ctx;
	memcpy(w, registers(uc), 33 * 8);
	for (int i = 0; i < 32; i++) memcpy(&w[34 + i], &uc->uc_mcontext->__ns.__v[i], 8);
	unw_init_local(&cur, &ctx);
	do {
		unw_word_t pc = 0, sp = 0, v = 0;
		unw_get_reg(&cur, UNW_REG_IP, &pc);
		unw_get_reg(&cur, UNW_REG_SP, &sp);
		struct frame *f = add_frame(c, pc, sp, exact);
		if (!f) return;
		for (int i = 0; i < 11; i++) {
			unw_get_reg(&cur, UNW_ARM64_X19 + i, &v);
			f->saved[i] = v;
		}
		for (int i = 0; i < 8; i++) {
			unw_fpreg_t d = 0;
			unw_get_fpreg(&cur, UNW_ARM64_D8 + i, &d);
			memcpy(&f->saved[11 + i], &d, 8);
		}
		exact = 0;
	} while (unw_step(&cur) > 0);
}

// frameless reports whether a thread is in macOS's own strlen() or its like. Those
// keep no frame, and the unwinder doesn't know them.
static int frameless(const uint64_t *regs) {
	unw_context_t ctx;
	unw_cursor_t cur;
	unw_proc_info_t info;
	unw_getcontext(&ctx);
	memcpy(&ctx, regs, 33 * 8);
	unw_init_local(&cur, &ctx);
	if (!unw_get_proc_info(&cur, &info) && info.end_ip) return 0;
	static const char system[] = "/usr/lib/system/";
	Dl_info in;
	uint64_t lr;
	return dladdr((void *)(uintptr_t)regs[32], &in) && !strncmp(in.dli_fname, system, sizeof system - 1) &&
	       memory_copy(regs[29] + 8, &lr, 8) == 8 && lr != regs[30];
}

static void climb(struct crash *c, ucontext_t *uc) {
	uint64_t *regs = registers(uc);
	climb_from(c, uc, 1);
	if (c->depth > 1) return;
	if (!frameless(regs)) return;
	regs[32] = regs[30];
	climb_from(c, uc, 0);
}

static void set_vectors(ucontext_t *uc, const uint64_t *vec) {
	memcpy(&uc->uc_mcontext->__ns.__v, vec, 256);
}

// foreign reports whether another process sent a signal. The system doesn't say
// so for SIGSEGV and SIGBUS, and for the others not if another signal came at the
// same time. Then the thread had no such fault, or one elsewhere.
static int foreign(const siginfo_t *si, const ucontext_t *uc) {
	if (si->si_pid) return si->si_pid != home;
	int address = si->si_signo == SIGSEGV || si->si_signo == SIGBUS;
	if (address && si->si_addr) return 0;
	unsigned why = uc->uc_mcontext->__es.__esr >> 26;
	if (why == 0x15) { // a system call: maybe the thread sent it itself
		uint64_t n = uc->uc_mcontext->__ss.__x[16];
		return n != SYS_kill && n != SYS___pthread_kill;
	}
	if (si->si_signo == SIGFPE) return why != 0x2c;
	if (si->si_signo == SIGABRT) return 1;
	if (si->si_signo == SIGILL || si->si_signo == SIGTRAP) return (why & ~5u) == 0x20; // an access of memory
	return address && uc->uc_mcontext->__es.__far != 0;
}

static void die(int sig, siginfo_t *si) {
	(void)si;
	signal(sig, SIG_DFL);
	pthread_kill(pthread_self(), sig);
}
#else
#if defined(__x86_64__)
static const int kept[NSAVED] = {3, 6, 12, 13, 14, 15}; // rbx, rbp, r12 to r15
static uint64_t *registers(ucontext_t *uc) { return (uint64_t *)uc->uc_mcontext.gregs; }

static void set_vectors(ucontext_t *uc, const uint64_t *vec) {
	struct _libc_fpstate *fp = uc->uc_mcontext.fpregs;
	if (!fp) return;
	memcpy(fp->_xmm, vec, sizeof fp->_xmm);
	fp->ftw = 0; // a function starts with an empty x87 stack
	fp->swd = 0;
}
#else
static const int kept[NSAVED] = {19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 72, 73, 74, 75, 76, 77, 78, 79}; // and d8 to d15
static uint64_t *registers(ucontext_t *uc) { return (uint64_t *)uc->uc_mcontext.regs; }

static void set_vectors(ucontext_t *uc, const uint64_t *vec) {
	unsigned char *p = (unsigned char *)uc->uc_mcontext.__reserved;
	for (uint32_t head[2]; memcpy(head, p, 8), head[0] && head[1]; p += head[1])
		if (head[0] == 0x46508001) memcpy(p + 16, vec, 256); // FPSIMD_MAGIC
}
#endif

struct climb {
	struct crash *c;
	int in;
};

static _Unwind_Reason_Code step(struct _Unwind_Context *u, void *arg) {
	struct climb *w = arg;
	int exact = 0;
	uint64_t pc = _Unwind_GetIPInfo(u, &exact);
	if (!w->in && !exact) return _URC_NO_REASON; // still in the signal handler
	struct frame *f = add_frame(w->c, pc, _Unwind_GetCFA(u), exact);
	if (!f) return _URC_END_OF_STACK;
	w->in = 1;
	for (int i = 0; i < NSAVED; i++) f->saved[i] = _Unwind_GetGR(u, kept[i]);
	return _URC_NO_REASON;
}

static void climb(struct crash *c, ucontext_t *uc) {
	(void)uc;
	struct climb w = {c, 0};
	_Unwind_Backtrace(step, &w);
}

static int foreign(const siginfo_t *si, const ucontext_t *uc) {
	(void)uc;
	return si->si_code <= 0 && !(si->si_code == SI_TKILL && si->si_pid == home);
}

static void die(int sig, siginfo_t *si) {
	signal(sig, SIG_DFL);
	syscall(SYS_rt_tgsigqueueinfo, getpid(), syscall(SYS_gettid), sig, si);
}
#endif

// look fills in where the thread was. A damaged stack may crash the unwinder:
// then what it found so far has to do.
static void look(struct slot *s, int sig, siginfo_t *si, ucontext_t *uc) {
	struct crash *c = &s->crash;
	uint64_t *regs = registers(uc);
	memset(c, 0, offsetof(struct crash, frames));
	c->slot = s->n;
	c->sig = (uint64_t)sig;
	c->code = (uint64_t)(int64_t)si->si_code;
	c->thrown = ~(uint64_t)0;
	c->addr = sig == SIGABRT ? 0 : (uint64_t)(uintptr_t)si->si_addr;
	memcpy(c->regs, regs, sizeof c->regs);
	if (sigsetjmp(s->out, 1)) {
		add_frame(c, LOST, ~(uint64_t)0, 0);
		goto done;
	}
	sigset_t set;
	sigemptyset(&set);
	for (size_t i = 0; i < NSIGNALS; i++) sigaddset(&set, crash_signals[i]);
	__atomic_store_n(&s->state, LOOKING, __ATOMIC_SEQ_CST);
	pthread_sigmask(SIG_UNBLOCK, &set, 0);
#if defined(__x86_64__)
	enum { SP = 15, PC = 16 };
#else
	enum { SP = 31, PC = 32 };
#endif
	int called = (sig == SIGSEGV || sig == SIGBUS) && regs[PC] == c->addr;
	if (called) { // something that isn't code: the unwinder starts at the caller
#if defined(__x86_64__)
		regs[PC] = *(uint64_t *)regs[SP];
		regs[SP] += 8;
#else
		regs[PC] = regs[30];
#endif
	}
	climb(c, uc);
	if (called) c->frames[0].exact = 0;
	name_frames(c);
	struct exceptions *e = exceptions && end_catch ? exceptions() : 0;
	if (e) {
		c->caught = (uintptr_t)e->caught;
		c->thrown = e->thrown;
	}
done:
	memcpy(regs, c->regs, sizeof c->regs);
}

// wait_mask lets through what the program has no handler for, so that it can
// still be killed or stopped. A handler shouldn't run in the middle of a crash.
static void wait_mask(void) {
	sigset_t set;
	sigfillset(&set);
	for (int i = 1; i < NSIG; i++) {
		struct sigaction sa;
		if (!sigaction(i, 0, &sa) && sa.sa_handler == SIG_DFL) sigdelset(&set, i);
	}
#ifdef __linux__
	sigdelset(&set, stop_sig);
#endif
	pthread_sigmask(SIG_SETMASK, &set, 0);
}

// in_hook reports whether this thread runs a hook of the program. The next
// patch would wait for it, so it can't wait for the next patch.
static int in_hook(void) { return safe.state == RUNNING && pthread_equal(safe.runner, pthread_self()); }

static struct slot *first_slot(void) { return __atomic_load_n(&slots, __ATOMIC_SEQ_CST); }

// take_slot returns 0 if there is no memory.
static struct slot *take_slot(void) {
	for (struct slot *s = first_slot(); s; s = s->next) {
		int none = FREE;
		if (__atomic_compare_exchange_n(&s->state, &none, TAKEN, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) return s;
	}
	struct slot *s = mmap(0, sizeof *s, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (s == MAP_FAILED) return 0;
	s->state = TAKEN;
	s->next = first_slot();
	do s->n = s->next ? s->next->n + 1 : 0;
	while (!__atomic_compare_exchange_n(&slots, &s->next, s, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST));
	return s;
}

static void on_crash(int sig, siginfo_t *si, void *arg) {
	int saved = errno;
	uint64_t version = applied;
	ucontext_t *uc = arg;
	for (struct slot *s = first_slot(); s; s = s->next)
		if (__atomic_load_n(&s->state, __ATOMIC_SEQ_CST) == LOOKING && pthread_equal(s->thread, pthread_self())) siglongjmp(s->out, 1);
	struct slot *s = 0;
	if (connected && getpid() == home && !foreign(si, uc) && !in_hook() && large_stack()) s = take_slot();
	if (!s) {
		die(sig, si);
		return;
	}
	s->thread = pthread_self();
#ifdef __APPLE__
	uintptr_t low = (uintptr_t)si, high = (uintptr_t)uc->uc_mcontext + uc->uc_mcsize;
#elif defined __aarch64__
	uintptr_t low = (uintptr_t)si, high = (uintptr_t)(uc + 1);
#else
	uintptr_t low = (uintptr_t)uc, high = (uintptr_t)(si + 1);
#endif
	__atomic_store_n(&s->low, low, __ATOMIC_SEQ_CST);
	__atomic_store_n(&s->high, high, __ATOMIC_SEQ_CST);
	look(s, sig, si, uc);
	s->crash.applied = version;
	wait_mask();
	__atomic_store_n(&s->state, WAITING, __ATOMIC_SEQ_CST);
	call_agent();
	int state, looks = 0;
	uint64_t give_up = now_ns() + 10000000000u;
	while ((state = __atomic_load_n(&s->state, __ATOMIC_SEQ_CST)) == WAITING || state == TOLD) {
		if (!connected) break;
		if (state == WAITING && ++looks > 200 && now_ns() > give_up) break; // the agent may wait for a lock that this thread holds
		struct timespec ts = {0, 5000000};
		nanosleep(&ts, 0);
	}
	__atomic_store_n(&s->high, 0, __ATOMIC_SEQ_CST);
	if (state == GOING) {
		for (uint64_t i = 0; i < s->to.catches; i++) end_catch();
		memcpy(registers(uc), s->to.regs, sizeof s->to.regs);
		set_vectors(uc, s->to.vec);
#ifdef __APPLE__
		if (sig == SIGABRT) uc->uc_sigmask = first_mask; // abort blocks all signals
#endif
	} else {
		sigset_t all;
		sigfillset(&all);
		pthread_sigmask(SIG_SETMASK, &all, 0); // it takes effect where the crash was
		die(sig, si);
	}
	__atomic_store_n(&s->state, FREE, __ATOMIC_SEQ_CST);
	errno = saved;
}

// swap_handler replaces a handler, 0 for the default. If a running program has set
// another one meanwhile, it gets that back.
static void swap_handler(int sig, const struct sigaction *by, void (*from)(int, siginfo_t *, void *)) {
	struct sigaction was;
	if (!sigaction(sig, by, &was) && (from ? was.sa_sigaction != from : was.sa_handler != SIG_DFL)) sigaction(sig, &was, 0);
}

// crash_init leaves signals alone that the program or its environment handles
// already. A handler that the program installs later replaces this one.
static void crash_init(const sigset_t *mask) {
	sigemptyset(&first_mask);
	if (!joined) first_mask = *mask;
	home = getpid();
	// Looking them up in a crash could need the loader's lock.
	exceptions = (struct exceptions * (*)(void)) dlsym(RTLD_DEFAULT, "__cxa_get_globals_fast");
	end_catch = (void (*)(void))dlsym(RTLD_DEFAULT, "__cxa_end_catch");
	connected = 1;
	// For a stack overflow. Only this thread gets one: the others belong to
	// the program.
	stack_t old;
	if (!joined && !sigaltstack(0, &old) && (old.ss_flags & SS_DISABLE)) {
		void *p = mmap(0, SPARE_SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		stack_t st = {.ss_sp = p, .ss_size = SPARE_SIZE};
		if (p != MAP_FAILED && !sigaltstack(&st, 0)) spare_stack = (uintptr_t)p;
	}
#ifdef __linux__
	if (!joined) see_main();
#endif
	for (size_t i = 0; i < NSIGNALS; i++) {
		struct sigaction sa, was;
		if (sigaction(crash_signals[i], 0, &was) || was.sa_handler != SIG_DFL) continue;
		memset(&sa, 0, sizeof sa);
		sa.sa_sigaction = on_crash;
		sa.sa_flags = SA_SIGINFO | SA_ONSTACK;
		sigfillset(&sa.sa_mask);
#ifdef __linux__
		sigdelset(&sa.sa_mask, stop_sig);
#endif
		swap_handler(crash_signals[i], &sa, 0);
	}
}

// crashes counts the threads that crashed and still exist.
static int crashes(void) {
	int n = 0;
	for (struct slot *s = first_slot(); s; s = s->next) n += __atomic_load_n(&s->state, __ATOMIC_SEQ_CST) != FREE;
	return n;
}

// crash_at reports whether an address is in what the kernel wrote about a crash:
// the thread doesn't go on where it says.
static int crash_at(uint64_t at) {
	for (struct slot *s = first_slot(); s; s = s->next)
		if (__atomic_load_n(&s->state, __ATOMIC_SEQ_CST) != FREE && at >= __atomic_load_n(&s->low, __ATOMIC_SEQ_CST) &&
		    at < __atomic_load_n(&s->high, __ATOMIC_SEQ_CST))
			return 1;
	return 0;
}

// crash_owns reports whether an address is where registers of a crash lie
// around.
static int crash_owns(uint64_t at) {
	for (struct slot *s = first_slot(); s; s = s->next)
		if (at - (uintptr_t)s < sizeof *s) return 1;
	return spare_stack && at - spare_stack < SPARE_SIZE;
}

// crash_tell passes on crashes that hotcraft hasn't heard of.
static int crash_tell(int fd) {
	for (struct slot *s = first_slot(); s; s = s->next) {
		struct crash *c = &s->crash;
		int waiting = WAITING;
		if (!__atomic_compare_exchange_n(&s->state, &waiting, TOLD, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) continue;
		uint64_t n = c->depth < 2 * HALF ? c->depth : 2 * HALF;
		uint32_t head[2] = {3, (uint32_t)(offsetof(struct crash, frames) + n * sizeof *c->frames)};
		if (write_full(fd, head, sizeof head) || write_full(fd, c, head[1])) return -1;
	}
	return 0;
}

// crash_settle passes on every crash until now, also of threads that are still
// looking where they were.
static int crash_settle(int fd, int wait) {
	for (uint64_t give_up = now_ns() + 1000000000u; wait && now_ns() < give_up;) {
		int busy = 0;
		for (struct slot *s = first_slot(); s; s = s->next) {
			int state = __atomic_load_n(&s->state, __ATOMIC_SEQ_CST);
			busy |= state == TAKEN || state == LOOKING;
		}
		if (!busy) break;
		struct timespec ts = {0, 200000};
		UNLOCKED(nanosleep, &ts, 0);
	}
	return crash_tell(fd);
}

static int crash_release(const void *p, uint32_t n) {
	uint64_t i;
	memcpy(&i, p, 8);
	struct slot *s = first_slot();
	while (s && s->n != i) s = s->next;
	if (!s || s->state != TOLD) return FAIL("no thread waits in slot %d", (int)i);
	int go = n == sizeof s->to;
	if (go) memcpy(&s->to, p, n);
	__atomic_store_n(&s->state, go ? GOING : DYING, __ATOMIC_SEQ_CST);
	return 0;
}

static void crash_end(void) {
	connected = 0;
	struct sigaction none = {.sa_handler = SIG_DFL}, is;
	for (size_t i = 0; joined && i < NSIGNALS; i++)
		if (!sigaction(crash_signals[i], 0, &is) && is.sa_sigaction == on_crash) swap_handler(crash_signals[i], &none, on_crash);
}

static void crash_forget(void) {
	connected = 0;
	for (struct slot *s = first_slot(); s; s = s->next) s->state = FREE, s->high = 0;
}
