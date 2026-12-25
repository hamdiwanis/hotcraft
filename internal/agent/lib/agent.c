// hotcraft agent: a small library preloaded into the program being edited.
//
// It makes no decisions. The hotcraft process links the new code and tells
// the agent what to do over a Unix socket: look up a symbol, write memory,
// register unwind tables, redirect functions.
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

#define PAGE_MAX_SIZE 65536
#ifdef __x86_64__
#define POOL_SIZE (64u << 20) // half of it is for what jumps lead to
#else
#define POOL_SIZE (32u << 20) // half code, half data
#endif

enum { OP_DLSYM = 2, OP_WRITE = 3, OP_EHREG = 4, OP_COMMIT = 5, OP_READ = 6, OP_PREPARE = 7, OP_APPLY = 8, OP_THREAD = 9, OP_STACKS = 10, OP_HOLD = 11, OP_CALL = 12, OP_RELEASE = 13, OP_AVOID = 14, OP_RESTORE = 16, OP_ORIGINAL = 40, OP_DEBUG = 70, OP_FORGET = 71, OP_EXPECT = 72, OP_SIGNAL = 73, OP_MAP = 74 };

struct hello {
	uint64_t slide, exe, pool, pool_size, page, pid, at_frame;
};

struct redirect {
	uint64_t at, to;
};

static char errbuf[256];
#define FAIL(...) (snprintf(errbuf, sizeof errbuf, __VA_ARGS__), -1)

extern void __register_frame(const void *);

static uint64_t now_ns(void) {
	struct timespec ts;
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return (uint64_t)ts.tv_sec * 1000000000u + (uint64_t)ts.tv_nsec;
}

// jump_size is how many bytes of the old function the jump replaces.
#if defined(__aarch64__)
enum { JUMP_SIZE = 4 };
static int make_jump(uint64_t at, uint64_t to, unsigned char *out) {
	int64_t d = (int64_t)(to - at);
	if (d < -(1ll << 27) || d >= (1ll << 27) || (d & 3)) return FAIL("jump out of range");
	uint32_t insn = 0x14000000u | ((uint32_t)(d >> 2) & 0x03ffffffu);
	memcpy(out, &insn, 4);
	return 0;
}
#elif defined(__x86_64__)
enum { JUMP_SIZE = 5 };
static int make_jump(uint64_t at, uint64_t to, unsigned char *out) {
	int64_t d = (int64_t)(to - (at + 5));
	if (d != (int32_t)d) return FAIL("jump out of range");
	int32_t rel = (int32_t)d;
	out[0] = 0xe9;
	memcpy(out + 1, &rel, 4);
	return 0;
}
#else
#error "hotcraft: unsupported CPU"
#endif

// What stop_threads returns when it can't stop a thread.
enum { DEAF = -2 };

// Code that no thread may be in, or return to, when the next jumps are
// written. On Linux, hotcraft looks from outside.
static struct {
	uint64_t from, to;
} avoid[16384];
static size_t navoid;

// inside reports whether a thread stopped at pc would resume in the middle
// of a jump, after its first byte.
static int inside(uint64_t pc, const struct redirect *r, size_t n) {
	if (JUMP_SIZE == 4) return 0; // one instruction: nothing is in the middle
	for (size_t i = 0; i < n; i++)
		if (pc > r[i].at && pc < r[i].at + JUMP_SIZE) return 1;
	return 0;
}

// ---------------------------------------------------------------- macOS
#ifdef __APPLE__
#include <libkern/OSCacheControl.h>
#include <mach-o/dyld.h>
#include <mach/mach.h>
#include <mach/mach_vm.h>

// The pool lives in the agent's own zero-filled data: dyld places the agent
// right after the program, so the pool is in reach of a direct branch.
static char pool_mem[POOL_SIZE + PAGE_MAX_SIZE];

static int find_program(struct hello *h) {
	for (uint32_t i = 0; i < _dyld_image_count(); i++) {
		const struct mach_header *mh = _dyld_get_image_header(i);
		if (mh && mh->filetype == MH_EXECUTE) {
			h->exe = (uint64_t)(uintptr_t)mh;
			h->slide = (uint64_t)_dyld_get_image_vmaddr_slide(i);
			return 0;
		}
	}
	return FAIL("no main program image");
}

static int make_pool(struct hello *h) {
	mach_vm_address_t a = ((mach_vm_address_t)pool_mem + h->page - 1) & ~(h->page - 1);
	// Fresh anonymous memory: unlike the library's own pages, it may become
	// executable.
	kern_return_t kr = mach_vm_allocate(mach_task_self(), &a, POOL_SIZE, VM_FLAGS_FIXED | VM_FLAGS_OVERWRITE);
	if (kr) return FAIL("pool: mach_vm_allocate: %d", kr);
	h->pool = a;
	return 0;
}

static int make_exec(uint64_t addr, uint64_t len) {
	kern_return_t kr = mach_vm_protect(mach_task_self(), addr, len, FALSE, VM_PROT_READ | VM_PROT_EXECUTE);
	if (kr) return FAIL("mach_vm_protect rx: %d", kr);
	sys_icache_invalidate((void *)addr, len);
	return 0;
}

// write_code replaces code without ever making its page non-executable: it
// patches a copy of the page and maps the copy over the original. A page
// can't be writable and executable at once on Apple silicon.
static int write_code(uint64_t at, const unsigned char *src, size_t n, uint64_t page) {
	task_t self = mach_task_self();
	mach_vm_address_t start = at & ~(page - 1), end = (at + n + page - 1) & ~(page - 1), copy = 0;
	mach_vm_size_t size = end - start;
	kern_return_t kr = mach_vm_allocate(self, &copy, size, VM_FLAGS_ANYWHERE);
	if (kr) return FAIL("mach_vm_allocate: %d", kr);
	memcpy((void *)copy, (void *)start, size);
	memcpy((void *)(copy + (at - start)), src, n);
	kr = mach_vm_protect(self, copy, size, FALSE, VM_PROT_READ | VM_PROT_EXECUTE);
	if (!kr) {
		mach_vm_address_t target = start;
		vm_prot_t cur, max;
		kr = mach_vm_remap(self, &target, size, 0, VM_FLAGS_FIXED | VM_FLAGS_OVERWRITE, self, copy, FALSE, &cur, &max,
				   VM_INHERIT_COPY);
		if (!kr) sys_icache_invalidate((void *)start, size);
	}
	mach_vm_deallocate(self, copy, size);
	return kr ? FAIL("mach_vm_remap: %d", kr) : 0;
}

static thread_act_t stopped[4096];
static size_t nstopped;

static int already_stopped(thread_act_t t) {
	for (size_t i = 0; i < nstopped; i++)
		if (stopped[i] == t) return 1;
	return 0;
}

static void resume_threads(void) {
	for (size_t i = 0; i < nstopped; i++) {
		thread_resume(stopped[i]);
		mach_port_deallocate(mach_task_self(), stopped[i]);
	}
	nstopped = 0;
}

// stop_threads suspends every other thread. Until resume_threads, nothing
// may take a lock (malloc, stdio): a stopped thread could hold it.
static int stop_threads(const struct redirect *r, size_t n) {
	task_t self = mach_task_self();
	thread_act_t me = mach_thread_self();
	int bad = 0, found;
	do {
		found = 0;
		thread_act_array_t list;
		mach_msg_type_number_t count;
		if (task_threads(self, &list, &count)) {
			bad = -1;
			break;
		}
		for (mach_msg_type_number_t i = 0; i < count; i++) {
			if (list[i] == me || already_stopped(list[i]) || nstopped == sizeof stopped / sizeof *stopped ||
			    thread_suspend(list[i])) {
				mach_port_deallocate(self, list[i]);
				continue;
			}
			stopped[nstopped++] = list[i];
			found = 1;
			// Reading the state waits until the thread has really stopped.
#if defined(__aarch64__)
			arm_thread_state64_t st;
			mach_msg_type_number_t c = ARM_THREAD_STATE64_COUNT;
			if (!thread_get_state(list[i], ARM_THREAD_STATE64, (thread_state_t)&st, &c) &&
			    inside(arm_thread_state64_get_pc(st), r, n))
				bad = 1;
#else
			x86_thread_state64_t st;
			mach_msg_type_number_t c = x86_THREAD_STATE64_COUNT;
			if (!thread_get_state(list[i], x86_THREAD_STATE64, (thread_state_t)&st, &c) && inside(st.__rip, r, n))
				bad = 1;
#endif
		}
		mach_vm_deallocate(self, (mach_vm_address_t)list, count * sizeof *list);
	} while (found); // again, for threads started meanwhile
	mach_port_deallocate(self, me);
	return bad;
}

// stacks lists where every thread is: its program counter and the return
// addresses on its stack. All code on macOS keeps frame pointers.
static uint64_t frames[65536];
static int unseen; // whether walk may have missed some

static size_t walk(void) {
	size_t n = 0, max = sizeof frames / sizeof *frames;
	task_t self = mach_task_self();
	unseen = 0;
	for (size_t i = 0; i < nstopped; i++) {
#if defined(__aarch64__)
		arm_thread_state64_t st;
		mach_msg_type_number_t c = ARM_THREAD_STATE64_COUNT;
		if (thread_get_state(stopped[i], ARM_THREAD_STATE64, (thread_state_t)&st, &c) || n + 2 > max) {
			unseen = 1;
			continue;
		}
		frames[n++] = arm_thread_state64_get_pc(st);
		frames[n++] = arm_thread_state64_get_lr(st);
		uint64_t fp = arm_thread_state64_get_fp(st);
#else
		x86_thread_state64_t st;
		mach_msg_type_number_t c = x86_THREAD_STATE64_COUNT;
		if (thread_get_state(stopped[i], x86_THREAD_STATE64, (thread_state_t)&st, &c) || n + 1 > max) {
			unseen = 1;
			continue;
		}
		frames[n++] = st.__rip;
		uint64_t fp = st.__rbp;
#endif
		for (int depth = 0; fp; depth++) {
			if (depth == 512 || n == max) {
				unseen = 1;
				break;
			}
			uint64_t pair[2];
			mach_vm_size_t got = 0; // a bad pointer is an error here, not a crash
			if (mach_vm_read_overwrite(self, fp, sizeof pair, (mach_vm_address_t)pair, &got) || got != sizeof pair) {
				unseen = 1;
				break;
			}
			frames[n++] = pair[1] & 0x7fffffffffff; // without a pointer signature
			if (pair[0] <= fp) {
				unseen |= pair[0] != 0; // on another stack
				break;
			}
			fp = pair[0];
		}
	}
	return n;
}

static size_t stacks(void) {
	(void)stop_threads(0, 0); // if one can't be stopped, the others still count
	size_t n = walk();
	resume_threads();
	return n;
}

// in_use returns which code to avoid a stopped thread is in, or returns to: -1
// is none, and navoid means that it can't tell.
static long in_use(void) {
	for (size_t n = navoid ? walk() : 0; n--;)
		for (size_t i = 0; i < navoid; i++) // a call can be a function's last instruction
			if (frames[n] >= avoid[i].from && frames[n] <= avoid[i].to) return (long)i;
	return navoid && unseen ? (long)navoid : -1;
}

static void sync_cores(void) {}
static int use_signal(int sig) { return (void)sig, 0; }
static void agent_init(void) {}
#endif

// ---------------------------------------------------------------- Linux
#ifdef __linux__
#include <fcntl.h>
#include <link.h>
#include <linux/futex.h>
#include <linux/membarrier.h>
#include <sys/syscall.h>
#include <ucontext.h>

#ifndef MAP_FIXED_NOREPLACE
#define MAP_FIXED_NOREPLACE 0x100000
#endif

struct span {
	uint64_t slide, lo, hi;
};

static int first_object(struct dl_phdr_info *info, size_t size, void *arg) {
	(void)size;
	struct span *s = arg; // the first object is the program
	s->slide = info->dlpi_addr;
	s->lo = UINT64_MAX;
	for (int i = 0; i < info->dlpi_phnum; i++) {
		const ElfW(Phdr) *p = &info->dlpi_phdr[i];
		if (p->p_type != PT_LOAD) continue;
		uint64_t a = info->dlpi_addr + p->p_vaddr;
		if (a < s->lo) s->lo = a;
		if (a + p->p_memsz > s->hi) s->hi = a + p->p_memsz;
	}
	return 1;
}

static struct span prog;

static int find_program(struct hello *h) {
	dl_iterate_phdr(first_object, &prog);
	h->exe = prog.lo;
	h->slide = prog.slide;
	return 0;
}

static int make_pool(struct hello *h) {
	uint64_t reach = JUMP_SIZE == 4 ? 100u << 20 : 1u << 30;
	uint64_t lo = prog.lo & ~(uint64_t)(PAGE_MAX_SIZE - 1);
	uint64_t hi = (prog.hi + PAGE_MAX_SIZE - 1) & ~(uint64_t)(PAGE_MAX_SIZE - 1);
	for (uint64_t d = 1u << 20; d + POOL_SIZE < reach; d += 4u << 20) {
		// Below the program first: the heap grows above it.
		uint64_t try[2] = {lo > d + POOL_SIZE + 65536 ? lo - d - POOL_SIZE : 0, hi + reach - POOL_SIZE - d};
		for (int i = 0; i < 2; i++) {
			if (!try[i]) continue;
			void *p = mmap((void *)try[i], POOL_SIZE, PROT_READ | PROT_WRITE,
				       MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED_NOREPLACE, -1, 0);
			if (p == (void *)try[i]) {
				h->pool = try[i];
				return 0;
			}
			if (p != MAP_FAILED) munmap(p, POOL_SIZE);
		}
	}
	return FAIL("no free memory near the program");
}

static int make_exec(uint64_t addr, uint64_t len) {
	if (mprotect((void *)addr, len, PROT_READ | PROT_EXEC)) return FAIL("mprotect rx: %s", strerror(errno));
	__builtin___clear_cache((char *)addr, (char *)addr + len);
	return 0;
}

// write_code runs with every other thread stopped.
static int write_code(uint64_t at, const unsigned char *src, size_t n, uint64_t page) {
	uint64_t start = at & ~(page - 1), end = (at + n + page - 1) & ~(page - 1);
	if (mprotect((void *)start, end - start, PROT_READ | PROT_WRITE | PROT_EXEC)) return FAIL("mprotect rwx: %d", errno);
	memcpy((void *)at, src, n);
	mprotect((void *)start, end - start, PROT_READ | PROT_EXEC);
	__builtin___clear_cache((char *)at, (char *)at + n);
	return 0;
}

// Threads are stopped with a signal: each one reports where it was and
// waits in the handler.
static int stop_sig;
static volatile uint32_t gen, parked;
static volatile uint64_t park_pc[4096];
static pid_t stopped[4096];
static size_t nstopped;

static long futex(volatile uint32_t *a, int op, uint32_t v, const struct timespec *t) {
	return syscall(SYS_futex, a, op | FUTEX_PRIVATE_FLAG, v, t, 0, 0);
}

static void on_stop(int sig, siginfo_t *si, void *uc_) {
	(void)sig;
	if (si->si_code != SI_QUEUE || si->si_pid != getpid()) return;
	int saved = errno;
	// The signal says which stop it belongs to. If that one is over, the
	// thread has nothing to wait for.
	uint32_t g = (uint32_t)si->si_value.sival_int;
	if (__atomic_load_n(&gen, __ATOMIC_SEQ_CST) != g) return;
	ucontext_t *uc = uc_;
#if defined(__x86_64__)
	uint64_t pc = (uint64_t)uc->uc_mcontext.gregs[REG_RIP];
#else
	uint64_t pc = uc->uc_mcontext.pc;
#endif
	uint32_t slot = __atomic_fetch_add(&parked, 1, __ATOMIC_SEQ_CST) & 0xffff;
	if (slot < 4096) park_pc[slot] = pc;
	__atomic_fetch_add(&parked, 0x10000, __ATOMIC_SEQ_CST); // the high half counts finished reports
	while (__atomic_load_n(&gen, __ATOMIC_SEQ_CST) == g) futex(&gen, FUTEX_WAIT, g, 0);
	errno = saved;
}

static void resume_threads(void) {
	__atomic_fetch_add(&gen, 1, __ATOMIC_SEQ_CST);
	futex(&gen, FUTEX_WAKE, INT32_MAX, 0);
	nstopped = 0;
}

static int open_tasks(void) {
	return (int)syscall(SYS_openat, AT_FDCWD, "/proc/self/task", O_RDONLY | O_DIRECTORY);
}

struct dirent64_raw {
	uint64_t ino;
	int64_t off;
	unsigned short len;
	unsigned char type;
	char name[];
};

// deaf reports whether a thread blocks the signal that would stop it, or
// returns ENDED.
enum { ENDED = 2 };
static int deaf(pid_t tid) {
	char path[64], *o = path, digits[12], buf[4096];
	int n = 0;
	for (const char *c = "/proc/self/task/"; *c;) *o++ = *c++;
	do digits[n++] = (char)('0' + tid % 10);
	while (tid /= 10);
	while (n) *o++ = digits[--n];
	for (const char *c = "/status"; (*o++ = *c++);) {}
	int fd = (int)syscall(SYS_openat, AT_FDCWD, path, O_RDONLY);
	if (fd < 0) return ENDED;
	long got = syscall(SYS_read, fd, buf, sizeof buf - 1);
	close(fd);
	if (got <= 0) return ENDED;
	buf[got] = 0;
	// A main thread that ended stays in the list as long as the others run.
	const char *at = strstr(buf, "State:\t");
	if (at && (at[7] == 'Z' || at[7] == 'X')) return ENDED;
	at = strstr(buf, "SigBlk:");
	if (!at) return 0;
	uint64_t mask = 0;
	for (at += 7; *at == ' ' || *at == '\t'; at++) {}
	for (; (*at >= '0' && *at <= '9') || (*at >= 'a' && *at <= 'f'); at++) mask = mask << 4 | (uint64_t)(*at <= '9' ? *at - '0' : *at - 'a' + 10);
	return mask >> (stop_sig - 1) & 1;
}

// alive counts the stopped threads that still exist: one may end between
// the signal and its report.
static size_t alive(pid_t pid) {
	size_t n = 0;
	for (size_t i = 0; i < nstopped; i++)
		if (!syscall(SYS_tgkill, pid, stopped[i], 0)) n++;
	return n;
}

// stop_threads: as on macOS, nothing may take a lock until resume_threads,
// so it lists threads with raw system calls instead of opendir.
static int stop_threads(const struct redirect *r, size_t n) {
	pid_t pid = getpid(), me = (pid_t)syscall(SYS_gettid);
	__atomic_store_n(&parked, 0, __ATOMIC_SEQ_CST);
	int found, bad = 0;
	if (!stop_sig) return DEAF;
	do {
		found = 0;
		int fd = open_tasks();
		if (fd < 0) return -1;
		static char buf[32768];
		long got;
		while ((got = syscall(SYS_getdents64, fd, buf, sizeof buf)) > 0) {
			for (long o = 0; o < got;) {
				struct dirent64_raw *d = (void *)(buf + o);
				o += d->len;
				pid_t tid = 0;
				for (const char *c = d->name; *c >= '0' && *c <= '9'; c++) tid = tid * 10 + (*c - '0');
				if (!tid || tid == me || nstopped == 4096) continue;
				size_t i = 0;
				while (i < nstopped && stopped[i] != tid) i++;
				if (i < nstopped) continue;
				int no = deaf(tid);
				if (no == ENDED) continue;
				if (no) {
					close(fd);
					return DEAF;
				}
				siginfo_t si;
				memset(&si, 0, sizeof si);
				si.si_code = SI_QUEUE;
				si.si_pid = pid;
				si.si_uid = getuid();
				si.si_value.sival_int = (int)gen;
				if (syscall(SYS_rt_tgsigqueueinfo, pid, tid, stop_sig, &si)) continue;
				stopped[nstopped++] = tid;
				found = 1;
			}
		}
		close(fd);
		uint64_t deadline = now_ns() + 1000000000u;
		for (int i = 1; (__atomic_load_n(&parked, __ATOMIC_SEQ_CST) >> 16) < nstopped; i++) {
			// A thread that has reported can't end, so this counts right.
			if (i % 50 == 0 && (__atomic_load_n(&parked, __ATOMIC_SEQ_CST) >> 16) >= alive(pid)) break;
			if (now_ns() > deadline) return -1; // slow, or it blocked the signal just now
			struct timespec ts = {0, 20000};
			syscall(SYS_nanosleep, &ts, 0);
		}
	} while (found);
	for (size_t i = 0; i < nstopped; i++)
		if (inside(park_pc[i], r, n)) bad = 1;
	return bad;
}

static long in_use(void) { return -1; }

// x86 requires every core to serialize before it runs code another core wrote.
static void sync_cores(void) {
#ifdef MEMBARRIER_CMD_PRIVATE_EXPEDITED_SYNC_CORE
	syscall(SYS_membarrier, MEMBARRIER_CMD_PRIVATE_EXPEDITED_SYNC_CORE, 0, 0);
#endif
}

static int unused(int sig) {
	struct sigaction sa;
	return !sigaction(sig, 0, &sa) && (sa.sa_handler == SIG_DFL || sa.sa_sigaction == on_stop);
}

// use_signal keeps the handlers of earlier signals: one may still arrive.
static int use_signal(int sig) {
	if (sig && !unused(sig)) return FAIL("the program uses signal %d", sig);
	for (int n = SIGRTMAX - 3; !sig && n >= SIGRTMIN; n--)
		if (unused(n)) sig = n;
	stop_sig = sig;
	if (!sig) return 0;
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = on_stop;
	sa.sa_flags = SA_SIGINFO | SA_RESTART;
	sigfillset(&sa.sa_mask);
	sigaction(sig, &sa, 0);
	return 0;
}

static void agent_init(void) {
#ifdef MEMBARRIER_CMD_REGISTER_PRIVATE_EXPEDITED_SYNC_CORE
	syscall(SYS_membarrier, MEMBARRIER_CMD_REGISTER_PRIVATE_EXPEDITED_SYNC_CORE, 0, 0);
#endif
	use_signal(0);
}
#endif

// ---------------------------------------------------------------- common

static uint64_t page_size;

// The redirects of one save, ready to be written.
static struct redirect plan[3 * 8192];
static unsigned char jumps[3 * 8192][8];
static size_t nplan;

// What must still be there, or else a debugger has just set a breakpoint.
static struct redirect expected[3 * 8192];
static size_t nexpected;

static int prepare(const struct redirect *r, size_t n) {
	nplan = nexpected = navoid = 0;
	if (n > sizeof plan / sizeof *plan) return FAIL("too many functions in one save");
	for (size_t i = 0; i < n; i++) {
		plan[i] = r[i];
		if (make_jump(r[i].at, r[i].to, jumps[i])) return -1;
	}
	nplan = n;
	return 0;
}

// restore prepares to write other bytes than a jump to an address.
static int restore(const struct redirect *r, size_t n) {
	nplan = nexpected = 0;
	if (n > sizeof plan / sizeof *plan) return FAIL("too many functions at once");
	for (size_t i = 0; i < n; i++) {
		plan[i] = r[i];
		memcpy(jumps[i], &r[i].to, sizeof jumps[i]);
	}
	nplan = n;
	return 0;
}

// original adds code to put back: an address, and 8 bytes, of which those that
// a jump takes count.
static int original(const struct redirect *r, size_t n) {
	if (n > sizeof plan / sizeof *plan - nplan) return FAIL("too many functions in one save");
	for (size_t i = 0; i < n; i++, nplan++) {
		plan[nplan] = r[i];
		memcpy(jumps[nplan], &r[i].to, JUMP_SIZE);
	}
	return 0;
}

// apply writes the jumps. Every other thread is stopped, so it must not take
// a lock: no malloc, no stdio.
static int apply(void) {
	int rc = 0;
	for (size_t i = 0; i < nexpected; i++)
		if (memcmp((void *)expected[i].at, &expected[i].to, JUMP_SIZE)) return FAIL("the code changed meanwhile");
	for (size_t i = 0; i < nplan && !rc; i++) rc = write_code(plan[i].at, jumps[i], JUMP_SIZE, page_size);
	sync_cores();
	return rc;
}

// commit redirects all functions in one stop, so no thread sees half a save.
static int commit(uint64_t *ns) {
	int busy = 0;
	uint64_t deaf_since = 0, start = now_ns();
	for (uint64_t give_up = start + 5000000000u; now_ns() < give_up;) {
		uint64_t t0 = now_ns();
		int rc = 0;
		long used = -1;
		busy = stop_threads(plan, nplan);
		if (!busy && (used = in_use()) >= 0) busy = 1;
		if (!busy) rc = apply();
		resume_threads();
		if (used >= 0 && t0 - start > 1000000000u) return FAIL("in use: %ld", used);
		*ns = now_ns() - t0;
		// Signals are also blocked for a moment while a thread leaves a signal
		// handler or starts another thread. Only one that keeps it up is deaf.
		if (busy != DEAF) deaf_since = 0;
		else if (!deaf_since) deaf_since = t0;
		else if (t0 - deaf_since > 1000000000u)
			return FAIL("a thread of the program blocks signals, so it can't be stopped safely");
		if (!busy) return rc;
		usleep(1000);
	}
	return busy < 0 ? FAIL("the program's threads didn't stop in time")
			: FAIL("a thread stayed at the start of a function being replaced");
}

// The program's hooks (include/hotcraft.h) run on the thread that is held in
// hotcraft_frame(). If the program has no such call, they run on a thread of
// the agent's own.
static struct {
	pthread_mutex_t lock;
	pthread_cond_t wake;
	pid_t pid;
	int called;         // the program has called hotcraft_frame()
	int want;           // hold the next thread that does
	int held, own;      // there is such a thread, or the agent's own
	uint64_t tid, base; // of the held one, and where its stack was
	enum { IDLE, ASKED, RUNNING } state;
	void (*hook)(const void *);
	const void *arg;
} safe = {.lock = PTHREAD_MUTEX_INITIALIZER, .wake = PTHREAD_COND_INITIALIZER};

// run_hooks runs what OP_CALL asks for, with the lock held in between.
static void run_hooks(int held) {
	while (!held || safe.want) {
		if (safe.state != ASKED || held != safe.held) {
			pthread_cond_wait(&safe.wake, &safe.lock);
			continue;
		}
		safe.state = RUNNING;
		pthread_mutex_unlock(&safe.lock);
		safe.hook(safe.arg);
		pthread_mutex_lock(&safe.lock);
		safe.state = IDLE;
	}
}

static uint64_t thread_id(void) {
#ifdef __linux__
	return (uint64_t)syscall(SYS_gettid);
#else
	return 0;
#endif
}

// at_frame is what hotcraft_frame() calls.
static void at_frame(void) {
	if (!safe.called) safe.called = 1;
	if (!__atomic_load_n(&safe.want, __ATOMIC_ACQUIRE) || getpid() != safe.pid) return; // or it's a fork
	int saved = errno, cancel;
	pthread_setcancelstate(PTHREAD_CANCEL_DISABLE, &cancel);
	pthread_mutex_lock(&safe.lock);
	if (safe.want && !safe.held) {
		safe.held = 1;
		safe.tid = thread_id();
		safe.base = (uint64_t)(uintptr_t)__builtin_frame_address(0);
		run_hooks(1);
		safe.held = 0;
	}
	pthread_mutex_unlock(&safe.lock);
	pthread_setcancelstate(cancel, 0);
	errno = saved;
}

static void name_thread(const char *name) {
#ifdef __APPLE__
	pthread_setname_np(name);
#else
	pthread_setname_np(pthread_self(), name);
#endif
}

static void *own_thread(void *arg) {
	(void)arg;
	name_thread("hotcraft-hooks"); // "hotcraft" means that hcc is there
	// Like the agent's other thread, but it can be stopped, and a crash in a
	// hook looks like any other.
	sigset_t some;
	sigfillset(&some);
	const int keep[] = {SIGSEGV, SIGBUS, SIGFPE, SIGILL, SIGTRAP, SIGABRT, SIGSYS};
	for (size_t i = 0; i < sizeof keep / sizeof *keep; i++) sigdelset(&some, keep[i]);
#ifdef __linux__
	sigdelset(&some, stop_sig);
#endif
	pthread_sigmask(SIG_SETMASK, &some, 0);
	pthread_mutex_lock(&safe.lock);
	run_hooks(0);
	return 0;
}

// hold waits until a thread is in hotcraft_frame(), if want says so, and no
// hook is running.
static int hold(int want, uint64_t ms) {
	pthread_mutex_lock(&safe.lock);
	if (want) __atomic_store_n(&safe.want, 1, __ATOMIC_RELEASE);
	for (uint64_t end = now_ns() + ms * 1000000;;) {
		int ready = safe.state == IDLE && (!want || safe.held);
		pthread_mutex_unlock(&safe.lock);
		if (ready || now_ns() >= end) return ready;
		usleep(100);
		pthread_mutex_lock(&safe.lock);
	}
}

// call runs a hook. It returns 0 if the hook takes longer than ms.
static int call(uint64_t hook, uint64_t arg, uint64_t ms) {
	pthread_mutex_lock(&safe.lock);
	if (!safe.held && !safe.own) {
		pthread_t t;
		if (pthread_create(&t, 0, own_thread, 0)) {
			pthread_mutex_unlock(&safe.lock);
			return FAIL("no thread for the program's hooks");
		}
		pthread_detach(t);
		safe.own = 1;
	}
	safe.arg = (const void *)(uintptr_t)arg;
	safe.hook = (void (*)(const void *))(uintptr_t)hook;
	safe.state = ASKED;
	pthread_cond_broadcast(&safe.wake);
	pthread_mutex_unlock(&safe.lock);
	return hold(0, ms);
}

static void release(void) {
	pthread_mutex_lock(&safe.lock);
	__atomic_store_n(&safe.want, 0, __ATOMIC_RELEASE);
	pthread_cond_broadcast(&safe.wake);
	pthread_mutex_unlock(&safe.lock);
}

// The JIT interface of gdb and lldb, whose names are fixed.
struct jit_code_entry {
	struct jit_code_entry *next_entry, *prev_entry;
	const char *symfile_addr;
	uint64_t symfile_size;
};

struct {
	uint32_t version, action_flag;
	struct jit_code_entry *relevant_entry, *first_entry;
} __jit_debug_descriptor = {1, 0, 0, 0};

__attribute__((noinline)) void __jit_debug_register_code(void) { __asm__ volatile("" ::: "memory"); }

static void tell_debugger(struct jit_code_entry *e, uint32_t action) {
	__jit_debug_descriptor.relevant_entry = e;
	__jit_debug_descriptor.action_flag = action;
	__jit_debug_register_code();
	__jit_debug_descriptor.action_flag = 0;
}

static struct jit_code_entry *add_object(const void *p, size_t n) {
	struct jit_code_entry *e = mmap(0, sizeof *e + n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (e == MAP_FAILED) {
		(void)FAIL("mmap: %s", strerror(errno));
		return 0;
	}
	memcpy(e + 1, p, n);
	e->symfile_addr = (const char *)(e + 1);
	e->symfile_size = n;
	e->next_entry = __jit_debug_descriptor.first_entry;
	if (e->next_entry) e->next_entry->prev_entry = e;
	__jit_debug_descriptor.first_entry = e;
	tell_debugger(e, 1);
	return e;
}

static void drop_object(struct jit_code_entry *e) {
	if (e->next_entry) e->next_entry->prev_entry = e->prev_entry;
	if (e->prev_entry) e->prev_entry->next_entry = e->next_entry;
	else __jit_debug_descriptor.first_entry = e->next_entry;
	tell_debugger(e, 2);
	munmap(e, sizeof *e + e->symfile_size);
}

static int read_full(int fd, void *p, size_t n) {
	for (char *c = p; n;) {
		ssize_t r = read(fd, c, n);
		if (r < 0 && errno == EINTR) continue;
		if (r <= 0) return -1;
		c += r;
		n -= (size_t)r;
	}
	return 0;
}

static int write_full(int fd, const void *p, size_t n) {
	for (const char *c = p; n;) {
		ssize_t r = write(fd, c, n);
		if (r < 0 && errno == EINTR) continue;
		if (r <= 0) return -1;
		c += r;
		n -= (size_t)r;
	}
	return 0;
}

static int reply(int fd, int failed, const void *p, uint32_t n) {
	uint32_t head[2] = {failed ? 1u : 0u, failed ? (uint32_t)strlen(errbuf) : n};
	if (write_full(fd, head, sizeof head)) return -1;
	return write_full(fd, failed ? errbuf : p, head[1]);
}

static int handle(int fd, uint32_t op, unsigned char *p, uint32_t n) {
	uint64_t a = 0, b = 0;
	if (n >= 8) memcpy(&a, p, 8);
	if (n >= 16) memcpy(&b, p + 8, 8);
	switch (op) {
	case OP_DLSYM: {
		uint64_t v = (uint64_t)(uintptr_t)dlsym(RTLD_DEFAULT, (char *)p); // NUL-terminated by serve
		return reply(fd, 0, &v, 8);
	}
	case OP_WRITE: // address, 1 = code, bytes
		memcpy((void *)a, p + 16, n - 16);
		return reply(fd, b ? make_exec(a, (n - 16 + page_size - 1) & ~(page_size - 1)) : 0, 0, 0);
	case OP_EHREG: // address, length of a list of CIEs and FDEs ending in a zero word
#ifdef __APPLE__
		// libunwind takes one FDE at a time.
		for (uint64_t at = a; at < a + b;) {
			uint32_t len, id;
			memcpy(&len, (void *)at, 4);
			if (!len) break;
			memcpy(&id, (void *)(at + 4), 4);
			if (id) __register_frame((void *)at);
			at += 4 + len;
		}
#else
		__register_frame((void *)a);
#endif
		return reply(fd, 0, 0, 0);
	case OP_PREPARE:
		return reply(fd, prepare((struct redirect *)p, n / sizeof(struct redirect)), 0, 0);
	case OP_RESTORE: // address, 8 bytes, of which those that a jump takes count
		return reply(fd, restore((struct redirect *)p, n / sizeof(struct redirect)), 0, 0);
	case OP_ORIGINAL: // after OP_PREPARE
		return reply(fd, original((struct redirect *)p, n / sizeof(struct redirect)), 0, 0);
	case OP_EXPECT: // address, 8 bytes, of which those that a jump takes count
		if (n > sizeof expected) return reply(fd, FAIL("too many functions in one save"), 0, 0);
		memcpy(expected, p, n);
		nexpected = n / sizeof *expected;
		return reply(fd, 0, 0, 0);
	case OP_MAP: { // address, length
		void *at = (void *)(uintptr_t)a;
#ifdef __linux__
		void *m = mmap(at, b, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED_NOREPLACE, -1, 0);
		if (m != MAP_FAILED && m != at) munmap(m, b);
		return reply(fd, m != at ? FAIL("no free memory there") : 0, 0, 0);
#else
		return reply(fd, FAIL("no memory at %p", at), 0, 0);
#endif
	}
	case OP_SIGNAL:
		return reply(fd, use_signal((int)a), 0, 0);
	case OP_COMMIT: { // stop the threads from in here
		uint64_t ns = 0;
		int rc = commit(&ns);
		navoid = 0;
		return reply(fd, rc, &ns, 8);
	}
	case OP_APPLY: // hotcraft has stopped them
		return reply(fd, apply(), 0, 0);
	case OP_THREAD: { // the one thread hotcraft must not stop
		uint64_t id = thread_id();
		return reply(fd, 0, &id, 8);
	}
	case OP_STACKS: // on Linux, hotcraft looks from outside
#ifdef __APPLE__
		return reply(fd, 0, frames, (uint32_t)(stacks() * sizeof *frames));
#else
		return reply(fd, 0, 0, 0);
#endif
	case OP_HOLD: { // 1 = hold a thread, milliseconds
		uint64_t v[4] = {(uint64_t)hold(a != 0, b), (uint64_t)safe.called, safe.tid, safe.base};
		return reply(fd, 0, v, sizeof v);
	}
	case OP_CALL: { // function, argument, milliseconds
		uint64_t ms = 0;
		if (n >= 24) memcpy(&ms, p + 16, 8);
		int rc = call(a, b, ms);
		uint64_t v = rc == 1;
		return reply(fd, rc < 0, &v, 8);
	}
	case OP_AVOID: // first and last address of each piece of code
		if (n > sizeof avoid) return reply(fd, FAIL("too much old code to look for"), 0, 0);
		memcpy(avoid, p, n);
		navoid = n / sizeof *avoid;
		return reply(fd, 0, 0, 0);
	case OP_RELEASE:
		release();
		return reply(fd, 0, 0, 0);
	case OP_DEBUG: { // an object file about code that was written
		uint64_t e = (uint64_t)(uintptr_t)add_object(p, n);
		return reply(fd, !e, &e, 8);
	}
	case OP_FORGET:
		drop_object((struct jit_code_entry *)(uintptr_t)a);
		return reply(fd, 0, 0, 0);
	case OP_READ:
		return reply(fd, 0, (void *)a, (uint32_t)b);
	}
	(void)FAIL("unknown request %u", op);
	return reply(fd, 1, 0, 0);
}

static void *serve(void *arg) {
	int fd = (int)(intptr_t)arg;
	uint32_t head[2];
	name_thread("hotcraft");
	while (!read_full(fd, head, sizeof head)) {
		// OP_APPLY comes while the other threads are stopped. One of them may
		// hold malloc's lock.
		static unsigned char small[256];
		unsigned char *buf = head[1] < sizeof small ? small : malloc((size_t)head[1] + 1);
		if (!buf || read_full(fd, buf, head[1])) break;
		buf[head[1]] = 0;
		int rc = handle(fd, head[0], buf, head[1]);
		if (buf != small) free(buf);
		if (rc) break;
	}
	close(fd); // hotcraft is gone; the program goes on with the code it has
	release();
	return 0;
}

static int greet(int fd) {
	struct hello h = {0};
	page_size = h.page = (uint64_t)sysconf(_SC_PAGESIZE);
	h.pid = (uint64_t)getpid();
	h.pool_size = POOL_SIZE;
	h.at_frame = (uint64_t)(uintptr_t)at_frame;
	safe.pid = getpid();
	agent_init();
	int failed = find_program(&h) || make_pool(&h);
	if (!reply(fd, failed, &h, sizeof h) && !failed) return 0;
	close(fd);
	return -1;
}

// hotcraft_connect is also what a debugger calls after loading the agent
// into a program that is already running.
__attribute__((visibility("default"))) int hotcraft_connect(const char *path) {
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	snprintf(sa.sun_path, sizeof sa.sun_path, "%s", path);
	int fd = socket(AF_UNIX, SOCK_STREAM, 0);
	if (fd < 0 || connect(fd, (struct sockaddr *)&sa, sizeof sa)) {
		if (fd >= 0) close(fd);
		return -1;
	}
	if (greet(fd)) return -1;
	// The agent's thread takes no signals, so the program's handlers run
	// where they always did.
	sigset_t all, old;
	sigfillset(&all);
	pthread_sigmask(SIG_SETMASK, &all, &old);
	pthread_t t;
	int rc = pthread_create(&t, 0, serve, (void *)(intptr_t)fd);
	pthread_sigmask(SIG_SETMASK, &old, 0);
	if (rc) close(fd);
	else pthread_detach(t);
	return rc;
}

#ifdef __linux__
struct attached {
	int fd, file; // file is this library
	void *mem;
	size_t size;
};

// hotcraft_attach is the rest of a thread that hotcraft started in a program
// that is already running.
__attribute__((visibility("default"))) void *hotcraft_attach(const struct attached *p) {
	struct attached a = *p;
	char c;
	if (greet(a.fd)) return 0;
	// The first request comes when hotcraft is done with the memory it used.
	if (recv(a.fd, &c, 1, MSG_PEEK) == 1) munmap(a.mem, a.size);
	return serve((void *)(intptr_t)a.fd);
}
#endif

__attribute__((constructor)) static void start(void) {
	const char *p = getenv("HOTCRAFT_SOCKET");
	if (!p) return;
	char path[256];
	snprintf(path, sizeof path, "%s", p);
	// Programs this one starts are not being edited.
	unsetenv("HOTCRAFT_SOCKET");
	unsetenv("DYLD_INSERT_LIBRARIES");
	unsetenv("LD_PRELOAD");
	hotcraft_connect(path);
}
