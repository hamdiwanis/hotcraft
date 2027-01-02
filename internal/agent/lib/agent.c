// hotcraft agent: a small library preloaded into the program being edited.
//
// The hotcraft process links the new code and tells the agent what to do over a
// Unix socket: look up a symbol, write memory, register unwind tables, redirect
// functions. The agent only chooses what can't wait for an answer: which free
// memory new code gets (pool_near), before the program takes it, and while threads
// are stopped, whether one comes back to replaced code (beneath) and whether to
// try again or give up (commit).
#define _GNU_SOURCE
#undef _FORTIFY_SOURCE // its __memcpy_chk isn't the one below
#define _FORTIFY_SOURCE 0
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>
#ifdef __linux__
#include <sys/auxv.h>
#endif

#ifndef PTHREAD_RECURSIVE_MUTEX_INITIALIZER
#define PTHREAD_RECURSIVE_MUTEX_INITIALIZER PTHREAD_RECURSIVE_MUTEX_INITIALIZER_NP
#endif

#define PAGE_MAX_SIZE 65536
#ifdef __x86_64__
#define POOL_SIZE (64u << 20) // half of it is for what jumps lead to
#else
#define POOL_SIZE (32u << 20) // half code, half data
#endif

enum { OP_DLSYM = 2, OP_WRITE = 3, OP_EHREG = 4, OP_COMMIT = 5, OP_READ = 6, OP_PREPARE = 7, OP_APPLY = 8, OP_THREAD = 9, OP_STACKS = 10, OP_HOLD = 11, OP_CALL = 12, OP_RELEASE = 13, OP_AVOID = 14, OP_TLS = 15, OP_RESUME = 20, OP_SETTLE = 21, OP_CRASHED = 22, OP_MARK = 30, OP_THAW = 35, OP_ORIGINAL = 40, OP_POINTERS = 41, OP_THREADS = 42, OP_BEGIN = 50, OP_SPARE = 51, OP_STILL = 52, OP_BEGUN = 53 };
enum { OP_IMAGES = 60, OP_DLSYM_IN = 61, OP_POOL = 62, OP_HOLD_LOADS = 63, OP_GO = 64, OP_KEEP = 65, OP_CLAIM = 66, OP_DEBUG = 70, OP_FORGET = 71, OP_EXPECT = 72, OP_MAP = 74, OP_FILE = 80 };

struct hello {
	uint64_t slide, exe, pool, pool_size, page, pid, at_frame;
	uint64_t root, changes; // of a fork: the program it comes from, and how many changes it has
	uint64_t last_image;	// of a fork: up to this id, its images are the program's
	uint64_t first_images;	// up to this id, they were there before the agent
	uint64_t newest_image;	// of a fork: if this is another id, it has some of its own
};

// knock says which file a process runs.
struct knock {
	uint64_t pid, dev, ino, size, changed;
};

struct redirect {
	uint64_t at, to;
};

// Room for new thread-locals: every thread has its own copy of it.
struct spare {
	uint64_t offset, image, here, size; // from the thread pointer; what new threads start with; this thread's
};

static struct hello self;
static uint64_t page_size;

static char errbuf[256];
#define FAIL(...) (snprintf(errbuf, sizeof errbuf, __VA_ARGS__), -1)

// fail_still is for when threads are stopped, one of them perhaps with a lock
// that snprintf() or strerror() takes. It knows only %d, and that once.
static int fail_still(const char *why, int number) {
	char *to = errbuf, digits[12];
	for (int n = 0; *why; why++) {
		if (*why != '%') {
			*to++ = *why;
			continue;
		}
		do digits[n++] = (char)('0' + number % 10);
		while (number /= 10);
		while (n) *to++ = digits[--n];
		why++;
	}
	*to = 0;
	return -1;
}

static int no_memory(void) { return FAIL("the program can't get more memory: %s", strerror(errno)); }

#ifdef __APPLE__
#define SOCK_CLOEXEC 0 // it has none, so aside() does it a moment later
extern void __register_frame(const void *);
#endif

// In crash.c, which is compiled together with this file.
static void crash_init(const sigset_t *mask);
static int crash_tell(int fd);
static int crash_release(const void *p, uint32_t n);
static int crash_settle(int fd, int wait);
static int crashes(void);
static int crash_at(uint64_t at);
static int crash_owns(uint64_t at);
static void crash_end(void);
static void crash_forget(void); // in a fork

static int still; // hotcraft may have stopped the threads

// The ones of the C library may belong to a sanitizer, which looks at what they get.
#define HIDDEN __attribute__((visibility("hidden")))

HIDDEN void *memcpy(void *restrict to, const void *restrict from, size_t n) {
	for (size_t i = 0; i < n; i++) ((volatile char *)to)[i] = ((const char *)from)[i];
	return to;
}

HIDDEN void *memset(void *to, int c, size_t n) {
	for (size_t i = 0; i < n; i++) ((volatile char *)to)[i] = (char)c;
	return to;
}

HIDDEN size_t strlen(const char *s) {
	size_t n = 0;
	while (((const volatile char *)s)[n]) n++;
	return n;
}

HIDDEN int memcmp(const void *a, const void *b, size_t n) {
	const volatile unsigned char *p = a, *q = b;
	for (; n; n--, p++, q++)
		if (*p != *q) return *p - *q;
	return 0;
}

#ifdef __linux__
// One of them may have a lock of ThreadSanitizer, whose own functions take it.
#define UNLOCKED(call, ...) (still ? syscall(SYS_##call, __VA_ARGS__) : call(__VA_ARGS__))

HIDDEN char *(strchr)(const char *s, int c) {
	while (*s != (char)c)
		if (!*s++) return 0;
	return (char *)s;
}

HIDDEN char *(strrchr)(const char *s, int c) {
	const char *last = 0;
	do
		if (*s == (char)c) last = s;
	while (*s++);
	return (char *)last;
}

HIDDEN char *(strstr)(const char *s, const char *of) {
	for (;; s++) {
		size_t i = 0;
		while (of[i] && s[i] == of[i]) i++;
		if (!of[i]) return (char *)s;
		if (!*s) return 0;
	}
}

HIDDEN int bcmp(const void *a, const void *b, size_t n) { return memcmp(a, b, n); } // what clang makes of it
#else
#define UNLOCKED(call, ...) call(__VA_ARGS__)
#endif

static uint64_t now_ns(void) {
	struct timespec ts;
	UNLOCKED(clock_gettime, CLOCK_MONOTONIC, &ts);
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
	out[7] = 4;
	return 0;
}
#elif defined(__x86_64__) && defined(__linux__)
enum { JUMP_SIZE = 5 };
static int make_jump(uint64_t at, uint64_t to, unsigned char *out) {
	unsigned char before = to >> 62; // how many prefixes, which change nothing
	int64_t d = (int64_t)((to << 2 >> 2) - (at + before + 5));
	if (d != (int32_t)d) return FAIL("jump out of range");
	int32_t rel = (int32_t)d;
	memset(out, 0x48, before);
	out[before] = 0xe9;
	memcpy(out + before + 1, &rel, 4);
	out[7] = before + 5;
	return 0;
}
#else
#error "hotcraft works on Linux x86-64 and on Macs with Apple silicon"
#endif

static int read_full(int fd, void *p, size_t n) {
	for (char *c = p; n;) {
		ssize_t r = UNLOCKED(read, fd, c, n);
		if (r < 0 && errno == EINTR) continue;
		if (r <= 0) return -1;
		c += r;
		n -= (size_t)r;
	}
	return 0;
}

// quiet turns the signal off for a reader who is gone.
static void quiet(int fd) {
#ifdef __APPLE__
	int on = 1;
	setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &on, sizeof on);
#else
	(void)fd; // send_parts does that
#endif
}

static ssize_t send_parts(int fd, struct iovec *v, size_t n) {
	struct msghdr m = {.msg_iov = v, .msg_iovlen = n};
#ifdef __APPLE__
	return sendmsg(fd, &m, 0);
#else
	return syscall(SYS_sendmsg, fd, &m, MSG_NOSIGNAL); // the memory sanitizer's sendmsg() takes what the agent made for uninitialised
#endif
}

static int skip(int fd, size_t n) {
	char c[4096];
	for (size_t part; n; n -= part)
		if (read_full(fd, c, part = n < sizeof c ? n : sizeof c)) return -1;
	return 0;
}

static int write_full(int fd, const void *p, size_t n) {
	for (const char *c = p; n;) {
		struct iovec v = {(void *)(uintptr_t)c, n};
		ssize_t r = send_parts(fd, &v, 1);
		if (r < 0 && errno == EINTR) continue;
		if (r <= 0) return -1;
		c += r;
		n -= (size_t)r;
	}
	return 0;
}

// The connection. A program may close all files that it doesn't know, and get
// the same number for one of its own.
static struct {
	char path[sizeof((struct sockaddr_un *)0)->sun_path];
	int fd;
	ino_t ino;
} link_to = {.fd = -1};

static int is_ours(int fd) {
	struct stat st;
	return fd >= 0 && !UNLOCKED(fstat, fd, &st) && S_ISSOCK(st.st_mode) && st.st_ino == link_to.ino;
}

static int reply(int fd, int failed, const void *p, uint32_t n) {
	if (!is_ours(fd)) return -1;
	uint32_t head[2] = {failed ? 1u : 0u, failed ? (uint32_t)strlen(errbuf) : n};
	if (write_full(fd, head, sizeof head)) return -1;
	return write_full(fd, failed ? errbuf : p, head[1]);
}

// aside gives a file a high number, so the program's own files keep theirs.
// What the program runs with exec doesn't have it.
static int aside(int fd) {
	long most = sysconf(_SC_OPEN_MAX);
	int high = fcntl(fd, F_DUPFD_CLOEXEC, most > 0 && most < 1024 ? (int)most * 3 / 4 : 1000);
	if (high < 0) {
		fcntl(fd, F_SETFD, FD_CLOEXEC);
		return fd;
	}
	close(fd);
	return high;
}

// Threads of the program send something to wake[0] when the agent has to look.
static int wake[2] = {-1, -1};
static ino_t wake_ino[2];

static int open_wake(void) {
	if (wake[0] >= 0) return 0;
	if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, wake)) return -1;
	for (int i = 0; i < 2; i++) {
		struct stat st;
		wake[i] = aside(wake[i]);
		quiet(wake[i]);
		fcntl(wake[i], F_SETFL, O_NONBLOCK);
		if (!fstat(wake[i], &st)) wake_ino[i] = st.st_ino;
	}
	return 0;
}

// ours reports whether an end is still there. The program may have closed files
// it doesn't know and opened others.
static int ours(int end) {
	struct stat st;
	return !fstat(wake[end], &st) && st.st_ino == wake_ino[end] && S_ISSOCK(st.st_mode);
}

// call_agent has it look now. If that fails, it looks soon by itself.
static void call_agent(void) {
	struct iovec v = {"", 1};
	if (ours(1)) send_parts(wake[1], &v, 1);
}

// What stop_threads returns if it fails.
enum { HERE = 1, SLOW = -1, DEAF = -2, UNLISTED = -3, CROWDED = -4, SMALL = -5, FILTERED = -6, UNSEEN = -7 };
enum { MANY = 4096 }; // threads that can be stopped, as the messages say
static uint64_t stopped_since;

static int say(int why) {
	switch (why) {
	case HERE: return FAIL("a thread stayed at the start of a function being replaced");
	case DEAF: return FAIL("a thread of the program blocks signals, so it can't be stopped safely");
	case UNLISTED: return FAIL("the program's threads can't be listed: it has no free file descriptor, or can't see /proc");
	case SMALL: return FAIL("a thread of the program has no room for a signal on its stack, so it can't be stopped safely");
	case FILTERED: return FAIL("a thread of the program restricts its own system calls (seccomp) and could be killed by a signal");
	case UNSEEN: return FAIL("hcc can't see where a thread comes back to: nothing shows where its stack ends");
	case CROWDED: return FAIL("the program has more than 4096 threads, so they can't all be stopped");
	}
	return FAIL("the program's threads didn't stop in time");
}

// Code that no thread may be in, or return to, when the next jumps are
// written. On Linux, hotcraft looks from outside.
static struct {
	uint64_t from, to;
} avoid[65536];
static size_t navoid;

// The redirects of one save, ready to be written. The last byte of a jump is its size.
static struct redirect plan[3 * 8192];
static unsigned char jumps[3 * 8192][8];
static size_t nplan;

// How the reason ends if a save is only partly in the program. hotcraft looks for these.
#define PARTLY "and only some functions have their new code"
#define FORBIDDEN "the program doesn't allow new code in its memory"
#define OCCUPIED "the program uses the memory that new code should get"

// inside reports whether a thread stopped at pc would resume in the middle
// of a jump, after its first byte.
static int inside(uint64_t pc, const struct redirect *r, size_t n) {
	if (JUMP_SIZE == 4) return 0; // one instruction: nothing is in the middle
	for (size_t i = 0; i < n; i++)
		if (pc > r[i].at && pc < r[i].at + jumps[i][7]) return 1;
	return 0;
}

static void *map_at(uint64_t at, uint64_t size); // or 0 if something is there
#ifdef __APPLE__
static int map_kept(uint64_t from, uint64_t to, uint64_t most, uint64_t size, uint64_t *out);
#endif

// pool_near finds memory that a jump reaches from anywhere in the range, and
// the other way round. taken is what forks have elsewhere, from and to each.
static int pool_near(uint64_t from, uint64_t to, uint64_t size, const uint64_t *taken, size_t n, uint64_t *out) {
	uint64_t lo = from & ~(uint64_t)(PAGE_MAX_SIZE - 1);
	uint64_t hi = (to + PAGE_MAX_SIZE - 1) & ~(uint64_t)(PAGE_MAX_SIZE - 1);
	uint64_t most = JUMP_SIZE == 4 ? 1u << 27 : 0x7ff00000; // on x86-64 also the highest address in a -no-pie program
	uint64_t reach[3] = {most / 2, most / 2, most}; // some functions can't have a debugger's breakpoints if it is farther
	// What a fork maps for itself goes right below the libraries, where the same
	// memory has to be free: the first pool near a library is farther away.
	uint64_t gap = 1u << 28, agent = (uint64_t)(uintptr_t)plan;
#ifdef __APPLE__
	if (map_kept(lo, hi, most, size, out)) return 0;
#endif
	int far = JUMP_SIZE != 4 && hi - lo < gap && (agent > lo ? agent - lo : lo - agent) < 1ull << 40;
	for (int k = far ? 0 : 1; k < 3; k++) {
		uint64_t bottom = hi > reach[k] ? hi - reach[k] : PAGE_MAX_SIZE, top = lo + reach[k];
		if (hi < most && top > most) top = most;
		for (uint64_t d = (1u << 20) + (k ? 0 : gap); bottom + d + size <= top; d += 4u << 20) {
			// Below it first: the program's heap grows above it.
			uint64_t try[2] = {lo >= bottom + d + size ? lo - d - size : 0, top - d - size};
			for (int i = 0; i < 2; i++) {
				size_t t = 0;
				while (t < n && (taken[2 * t] >= try[i] + size || taken[2 * t + 1] <= try[i])) t++;
				if (!try[i] || t < n || !map_at(try[i], size)) continue;
				*out = try[i];
				return 0;
			}
		}
	}
	return FAIL("no free memory near the program");
}

struct image {
	uint64_t id; // another one for each load
	uint64_t slide, lo, hi;
	uint64_t tls_module, tls_offset; // Linux: of its thread-locals; the offset holds if all threads have the same
	uint64_t inode, size, changed;	 // of its file, when it was loaded
	uint64_t name_len;
	char *name;
};

// In the memory that memory_next is at, pointers are only at multiples of 8, and
// have no tags: malloc's counters often look like one that has.
static int neat, untagged;

typedef void each_image(const struct image *im, const char *name);
static void each_loaded(each_image *f);
static uint64_t adds(void);  // how many images were ever loaded
static uint64_t moves(void); // that, and how many were closed

// ---------------------------------------------------------------- macOS
#ifdef __APPLE__
#include <libkern/OSCacheControl.h>
#include <mach-o/dyld.h>
#include <mach-o/getsect.h>
#include <mach-o/loader.h>
#include <mach/mach.h>
#include <mach/mach_vm.h>
#include <mach/shared_region.h>

// The pool lives in the agent's own zero-filled data: dyld places the agent
// right after the program, so the pool is in reach of a direct branch. The rest
// is for more pools: malloc's own memory takes most of what follows, and macOS
// gives none below the program.
enum { MORE = 64 << 20 };
static char pool_mem[POOL_SIZE + MORE + PAGE_MAX_SIZE];
static unsigned char given[MORE / PAGE_MAX_SIZE];

// An agent that is loaded later lands too far from the program. It uses what the
// first one kept. The name changes with the struct: the first may be older.
__attribute__((visibility("default"))) struct {
	uint64_t at;
	unsigned char *given;
} hotcraft_kept_1 = {0, given};
static __typeof__(hotcraft_kept_1) *kept = &hotcraft_kept_1;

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

static void which_file(struct knock *k) {
	char path[4096];
	uint32_t n = sizeof path;
	struct stat st;
	if (_NSGetExecutablePath(path, &n) || stat(path, &st)) return;
	k->dev = (uint64_t)st.st_dev, k->ino = st.st_ino, k->size = (uint64_t)st.st_size;
	k->changed = (uint64_t)st.st_mtimespec.tv_sec * 1000000000u + (uint64_t)st.st_mtimespec.tv_nsec;
}

static void *map_at(uint64_t at, uint64_t size) {
	mach_vm_address_t a = at;
	uint64_t i = (at - kept->at) / PAGE_MAX_SIZE, n = (size + PAGE_MAX_SIZE - 1) / PAGE_MAX_SIZE;
	if (at < kept->at || at - kept->at >= MORE)
		return mach_vm_allocate(mach_task_self(), &a, size, VM_FLAGS_FIXED) ? 0 : (void *)a;
	if ((at - kept->at) % PAGE_MAX_SIZE || n > sizeof given - i || memchr(kept->given + i, 1, n)) return 0;
	if (mach_vm_allocate(mach_task_self(), &a, size, VM_FLAGS_FIXED | VM_FLAGS_OVERWRITE)) return 0;
	memset(kept->given + i, 1, n);
	return (void *)a;
}

static int reaches(uint64_t from, uint64_t to, uint64_t most, uint64_t at, uint64_t end) {
	return (end > to ? end : to) - (at < from ? at : from) <= most;
}

// map_kept takes memory that an agent has kept for this, if a jump reaches it.
static int map_kept(uint64_t from, uint64_t to, uint64_t most, uint64_t size, uint64_t *out) {
	for (uint64_t i = 0; i < sizeof given; i++) {
		uint64_t at = kept->at + i * PAGE_MAX_SIZE;
		if (!reaches(from, to, most, at, at + size) || !map_at(at, size)) continue;
		*out = at;
		return 1;
	}
	return 0;
}

static void image_of(const struct mach_header *mh, intptr_t slide, struct image *im) {
	const struct mach_header_64 *h = (const void *)mh;
	im->slide = (uint64_t)slide;
	im->lo = im->hi = (uint64_t)(uintptr_t)mh;
	const char *at = (const char *)(h + 1);
	for (uint32_t i = 0; i < h->ncmds; i++) {
		const struct segment_command_64 *c = (const void *)at;
		uint64_t end = c->cmd == LC_SEGMENT_64 && strcmp(c->segname, SEG_LINKEDIT) ? c->vmaddr + im->slide + c->vmsize : 0;
		if (end > im->hi) im->hi = end;
		at += c->cmdsize;
	}
}

static int make_pool(struct hello *h) {
	mach_vm_address_t a = ((mach_vm_address_t)pool_mem + h->page - 1) & ~(h->page - 1);
	struct image im;
	image_of((const void *)(uintptr_t)h->exe, (intptr_t)h->slide, &im);
	hotcraft_kept_1.at = a + POOL_SIZE;
	if (!reaches(im.lo, im.hi, 1u << 27, a, a + POOL_SIZE)) {
		__typeof__(kept) first = dlsym(RTLD_DEFAULT, "hotcraft_kept_1");
		if (first && first->at) kept = first;
		for (h->pool_size = 8u << 20; h->pool_size >= 1u << 20; h->pool_size /= 2)
			if (!pool_near(im.lo, im.hi, h->pool_size, 0, 0, &h->pool)) return 0;
		h->pool_size = POOL_SIZE;
		if (!reaches(im.hi, im.hi, 1u << 27, a, a + POOL_SIZE)) return -1;
	}
	// Fresh anonymous memory: unlike the library's own pages, it may become
	// executable.
	kern_return_t kr = mach_vm_allocate(mach_task_self(), &a, POOL_SIZE, VM_FLAGS_FIXED | VM_FLAGS_OVERWRITE);
	if (kr) return FAIL("pool: mach_vm_allocate: %d", kr);
	h->pool = a;
	return 0;
}

static int fill_pool(uint64_t at, uint64_t n) { return (void)at, (void)n, 0; }
static void drop_pool(void) {
	if (self.pool - kept->at < MORE) memset(kept->given + (self.pool - kept->at) / PAGE_MAX_SIZE, 0, self.pool_size / PAGE_MAX_SIZE);
}

// dyld's own list can change while it is read, so this is a copy.
static pthread_mutex_t loaded_lock = PTHREAD_MUTEX_INITIALIZER;
static struct image *loaded;
static size_t nloaded;
static uint64_t nadded, nremoved;

static uint64_t adds(void) { return __atomic_load_n(&nadded, __ATOMIC_SEQ_CST); }
static uint64_t moves(void) { return adds() + __atomic_load_n(&nremoved, __ATOMIC_SEQ_CST); }

static void image_added(const struct mach_header *mh, intptr_t slide) {
	struct image im = {0};
	Dl_info info;
	image_of(mh, slide, &im);
	im.name = dladdr(mh, &info) && info.dli_fname ? strdup(info.dli_fname) : 0;
	pthread_mutex_lock(&loaded_lock);
	struct image *p = realloc(loaded, (nloaded + 1) * sizeof *p);
	if (p) loaded = p, p[nloaded++] = im;
	pthread_mutex_unlock(&loaded_lock);
	__atomic_add_fetch(&nadded, 1, __ATOMIC_SEQ_CST);
}

static void image_removed(const struct mach_header *mh, intptr_t slide) {
	(void)slide;
	pthread_mutex_lock(&loaded_lock);
	for (size_t i = 0; i < nloaded; i++) {
		if (loaded[i].lo != (uint64_t)(uintptr_t)mh) continue;
		free(loaded[i].name);
		memmove(&loaded[i], &loaded[i + 1], (--nloaded - i) * sizeof *loaded);
		break;
	}
	pthread_mutex_unlock(&loaded_lock);
	__atomic_add_fetch(&nremoved, 1, __ATOMIC_SEQ_CST);
}

static void each_loaded(each_image *f) {
	pthread_mutex_lock(&loaded_lock);
	for (size_t i = 0; i < nloaded; i++)
		if (loaded[i].name) f(&loaded[i], loaded[i].name);
	pthread_mutex_unlock(&loaded_lock);
}

static int memory_open(void) { return 0; }
static void memory_close(void) {}

static int unused, blank; // nothing ever used that area; its pages are zero until something does

// next_area goes on to the next writable memory, and says if it's a stack.
static int next_area(uint64_t *from, uint64_t *to, int *stack) {
	for (mach_vm_address_t a = *to;;) {
		mach_vm_size_t size = 0;
		natural_t depth = 1024;
		vm_region_submap_short_info_data_64_t info; // the long one counts pages, which takes five times as long
		mach_msg_type_number_t n = VM_REGION_SUBMAP_SHORT_INFO_COUNT_64;
		if (mach_vm_region_recurse(mach_task_self(), &a, &size, &depth, (vm_region_recurse_info_t)&info, &n)) return 0;
		*from = a;
		*to = a += size;
		*stack = info.user_tag == VM_MEMORY_STACK;
		neat = untagged = info.user_tag == VM_MEMORY_MALLOC; // malloc's own data, not what it returns
		unused = info.share_mode == SM_EMPTY;
		blank = !info.external_pager && !info.shadow_depth;
		if (info.protection & VM_PROT_WRITE) return 1;
	}
}

// memory_next leaves out the stacks, the pages of the system's libraries that
// nothing has written to, as there are hundreds of megabytes of those, and what
// nothing has used yet: ThreadSanitizer reserves terabytes.
static int memory_next(uint64_t *from, uint64_t *to) {
	static uint64_t end;
	static int pages[4096];
	int stack = 0;
	if (!*to) end = 0;
	for (;;) {
		if (*to >= end) {
			if (!next_area(from, to, &stack)) return 0;
			end = *to;
			if (stack || unused) continue;
			*to = *from;
		}
		*from = *to;
		*to = end;
		int system = *from - SHARED_REGION_BASE_ARM64 < SHARED_REGION_SIZE_ARM64;
		if (!system && !blank) return 1;
		neat |= system;
		mach_vm_size_t n = (end - *from) / page_size;
		if (n > sizeof pages / sizeof *pages) n = sizeof pages / sizeof *pages;
		if (mach_vm_page_range_query(mach_task_self(), *from, n * page_size, (mach_vm_address_t)(uintptr_t)pages, &n) || !n) return 1;
		const int own = VM_PAGE_QUERY_PAGE_DIRTY | VM_PAGE_QUERY_PAGE_COPIED | VM_PAGE_QUERY_PAGE_PAGED_OUT;
#define WRITTEN(i) (pages[i] & own || (system ? !(pages[i] & VM_PAGE_QUERY_PAGE_EXTERNAL) : pages[i] & VM_PAGE_QUERY_PAGE_PRESENT))
		mach_vm_size_t i = 0, j;
		while (i < n && !WRITTEN(i)) i++;
		for (j = i; j < n && WRITTEN(j);) j++;
#undef WRITTEN
		if (i == n) {
			*to = *from + n * page_size;
			continue;
		}
		*to = *from + j * page_size;
		*from += i * page_size;
		return 1;
	}
}

static uint64_t memory_copy(uint64_t at, void *to, uint64_t n) {
	mach_vm_size_t got = 0;
	return mach_vm_read_overwrite(mach_task_self(), at, n, (mach_vm_address_t)(uintptr_t)to, &got) ? 0 : got;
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

static int write_data(uint64_t at, const unsigned char *src, size_t n, int prot, uint64_t page) {
	if (prot & VM_PROT_EXECUTE) return write_code(at, src, n, page);
	mach_vm_address_t start = at & ~(page - 1), end = (at + n + page - 1) & ~(page - 1);
	kern_return_t kr = 0;
	if (!(prot & VM_PROT_WRITE)) kr = mach_vm_protect(mach_task_self(), start, end - start, FALSE, VM_PROT_READ | VM_PROT_WRITE | VM_PROT_COPY);
	if (kr) return FAIL("mach_vm_protect rw: %d", kr);
	memcpy((void *)at, src, n);
	if (!(prot & VM_PROT_WRITE)) mach_vm_protect(mach_task_self(), start, end - start, FALSE, prot);
	return 0;
}

// A page that gets jumps, a copy that has them, and the page as it was.
static struct page {
	mach_vm_address_t at, now, was;
	vm_prot_t prot; // the program may have made its own code writable
} pages[2 * 3 * 8192];
static size_t npages;

static kern_return_t map_page(mach_vm_address_t from, mach_vm_address_t *at, int flags, vm_prot_t *prot) {
	vm_prot_t max;
	return mach_vm_remap(mach_task_self(), at, page_size, 0, flags, mach_task_self(), from, FALSE, prot, &max, VM_INHERIT_COPY);
}

static kern_return_t put_page(mach_vm_address_t from, mach_vm_address_t at) {
	vm_prot_t prot;
	kern_return_t kr = map_page(from, &at, VM_FLAGS_FIXED | VM_FLAGS_OVERWRITE, &prot);
	if (!kr) sys_icache_invalidate((void *)at, page_size);
	return kr;
}

static kern_return_t copy_page(mach_vm_address_t at, struct page **out) {
	for (size_t i = npages; i--;)
		if (pages[i].at == at) return *out = &pages[i], 0;
	struct page *p = *out = &pages[npages++];
	*p = (struct page){.at = at};
	kern_return_t kr = map_page(at, &p->was, VM_FLAGS_ANYWHERE, &p->prot);
	if (!(p->prot & VM_PROT_EXECUTE)) p->prot = VM_PROT_READ | VM_PROT_EXECUTE; // new memory for jumps
	if (!kr) kr = mach_vm_allocate(mach_task_self(), &p->now, page_size, VM_FLAGS_ANYWHERE);
	if (!kr) memcpy((void *)p->now, (void *)at, page_size);
	return kr;
}

// write_plan prepares all that can fail for lack of memory before it changes
// anything. If a page still can't be put in its place, the others go back.
static int write_plan(void) {
	kern_return_t kr = 0;
	int rc = 0;
	npages = 0;
	for (size_t i = 0; i < nplan; i++)
		for (size_t n = 0; n < jumps[i][7] && !kr; n++) {
			uint64_t at = plan[i].at + n;
			struct page *p;
			if (!(kr = copy_page(at & ~(page_size - 1), &p))) ((unsigned char *)p->now)[at & (page_size - 1)] = jumps[i][n];
		}
	for (size_t i = 0; i < npages && !kr; i++) kr = mach_vm_protect(mach_task_self(), pages[i].now, page_size, FALSE, pages[i].prot);
	if (kr) rc = fail_still("no memory for the jumps: %d", kr);
	for (size_t i = 0; i < npages && !kr; i++) {
		if (!(kr = put_page(pages[i].now, pages[i].at))) continue;
		rc = fail_still("mach_vm_remap: %d", kr);
		for (size_t k = i + 1; k--;)
			if (put_page(pages[k].was, pages[k].at)) rc = fail_still("mach_vm_remap: %d, " PARTLY, kr);
	}
	for (size_t i = 0; i < npages; i++) {
		if (pages[i].now) mach_vm_deallocate(mach_task_self(), pages[i].now, page_size);
		if (pages[i].was) mach_vm_deallocate(mach_task_self(), pages[i].was, page_size);
	}
	return rc;
}

static thread_act_t stopped[MANY];
static size_t nstopped;
static int running; // whether there may be a thread that didn't stop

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

// A thread that was stopped, and a copy of the part of its stack that is in
// use, which follows this. Without a program counter, it's a stack that no
// thread is on at the moment.
struct thread {
	uint64_t pc, sp, fp, link, regs[31];
	uint64_t low, from, size; // where the stack's memory begins; what is copied
};

// state fills in what is known of a stopped thread.
static int state(size_t i, struct thread *t) {
	arm_thread_state64_t st;
	mach_msg_type_number_t c = ARM_THREAD_STATE64_COUNT;
	if (thread_get_state(stopped[i], ARM_THREAD_STATE64, (thread_state_t)&st, &c)) return -1;
	t->pc = arm_thread_state64_get_pc(st);
	t->sp = arm_thread_state64_get_sp(st);
	t->fp = arm_thread_state64_get_fp(st);
	t->link = arm_thread_state64_get_lr(st);
	memcpy(t->regs, st.__x, sizeof st.__x);
	return 0;
}

// Grand Central Dispatch keeps threads in reserve that never ran.
static int never_ran(const struct thread *t) { return !t->pc && !t->sp; }

// stop_threads suspends every other thread. Until resume_threads, nothing
// may take a lock (malloc, stdio): a stopped thread could hold it.
static int stop_threads(const struct redirect *r, size_t n) {
	task_t self = mach_task_self();
	thread_act_t me = mach_thread_self();
	stopped_since = now_ns();
	int bad = 0, found, tries = 0;
	do {
		found = running = 0;
		thread_act_array_t list;
		mach_msg_type_number_t count;
		if (task_threads(self, &list, &count)) {
			bad = -1, running = 1;
			break;
		}
		for (mach_msg_type_number_t i = 0; i < count; i++) {
			int skip = list[i] == me || already_stopped(list[i]);
			if (!skip && (nstopped == MANY || thread_suspend(list[i]))) skip = running = 1;
			if (running && nstopped == MANY) bad = CROWDED;
			if (skip) {
				mach_port_deallocate(self, list[i]);
				continue;
			}
			stopped[nstopped++] = list[i];
			found = 1;
			// Reading the state waits until the thread has really stopped.
			struct thread t;
			if (!state(nstopped - 1, &t) && inside(t.pc, r, n)) bad = bad ? bad : 1;
		}
		mach_vm_deallocate(self, (mach_vm_address_t)list, count * sizeof *list);
		if (running && !found) usleep(100); // it may just be ending
	} while (found || (running && tries++ < 10)); // again, for threads started meanwhile
	mach_port_deallocate(self, me);
	return bad;
}

// stacks lists where every thread is. For each: its id, the CPU time it has
// used outside the system and 1 more, whether calls may be missing, its stack pointer, where the memory of
// its stack begins, or 0, the number of addresses that follow, its program
// counter and the return addresses that frame pointers lead to. An entry
// without addresses is about threads that couldn't be read at all.
static uint64_t frames[65536];
static int unseen; // whether walk may have missed some

// What calls a signal handler. The interrupted function isn't on the stack.
static uint64_t trampoline;
static int interrupts(uint64_t pc) { return trampoline && pc > trampoline && pc - trampoline <= 256; }

// began reports whether an address is on a stack that the system made for a
// thread. The calls on one of the program's own don't lead back to it. low is
// where that stack's memory begins, or 0 if sp is on another one.
static int began(uint64_t at, uint64_t sp, uint64_t *low) {
	uint64_t from, to = at;
	int stack;
	if (!next_area(&from, &to, &stack) || at < from || !stack) return 0;
	*low = sp >= from && sp < to ? from : 0;
	return 1;
}

// Where a library has its code and its compact unwind table. A new one is at the
// end, so that a walk needs no lock.
static struct unwinds {
	uint64_t from, to;
	const unsigned char *info;
} unwinds[16384];
static size_t nunwinds;

static uint32_t word(const unsigned char *at) { return *(const uint32_t *)(const void *)at; }

// entry_before returns the last of n entries that begins at or before an offset, or n.
static size_t entry_before(const unsigned char *at, size_t n, size_t size, uint32_t mask, uint64_t off) {
	size_t from = 0, to = n;
	while (from < to) {
		size_t mid = (from + to) / 2;
		if ((word(at + mid * size) & mask) <= off) from = mid + 1;
		else to = mid;
	}
	return from ? from - 1 : n;
}

static int is_call(uint32_t code) { return code >> 26 == 0x25 || (code & 0xfefff000) == 0xd63f0000; }

// unlinked reports whether a function with an address in it may save where it returns to,
// but leave the frame pointer as it is, as __cxa_begin_catch does. Its caller isn't
// among those that frame pointers lead to. Only a function with an entry of its own
// for debuggers, in DWARF, can be one.
static int unlinked(uint64_t at) {
	enum { IN_PAGE = 0xffffff, DWARF = 3 };
	const struct unwinds *u = unwinds, *end = u + __atomic_load_n(&nunwinds, __ATOMIC_ACQUIRE);
	while (u < end && (at < u->from || at >= u->to)) u++;
	if (u == end || word(u->info) != 1) return 0;
	const unsigned char *info = u->info, *index = info + word(info + 20);
	size_t pages = word(info + 24), common = word(info + 8), i = entry_before(index, pages, 12, ~0u, at - u->from);
	if (i + 1 >= pages || !word(index + i * 12 + 4)) return 0;
	const unsigned char *page = info + word(index + i * 12 + 4), *list = page + (word(page + 4) & 0xffff);
	size_t n = word(page + 4) >> 16, k;
	uint64_t base = u->from, next = word(index + (i + 1) * 12);
	uint32_t how;
	if (word(page) == 2) {
		if ((k = entry_before(list, n, 8, ~0u, at - base)) == n) return 0;
		how = word(list + k * 8 + 4);
		if (k + 1 < n) next = word(list + (k + 1) * 8);
		list += k * 8;
	} else {
		uint32_t first = word(index + i * 12);
		base += first;
		if ((k = entry_before(list, n, 4, IN_PAGE, at - base)) == n) return 0;
		uint32_t which = word(list + k * 4) >> 24;
		how = which < common ? word(info + word(info + 4) + which * 4) : word(page + (word(page + 8) & 0xffff) + (which - common) * 4);
		next = k + 1 < n ? word(list + (k + 1) * 4) & IN_PAGE : next - first;
		list += k * 4;
	}
	if ((how >> 24 & 15) != DWARF) return 0;
	const unsigned char *code = (const unsigned char *)(uintptr_t)base;
	for (uint64_t off = word(list) & (word(page) == 2 ? ~0u : IN_PAGE); off < next; off += 4) {
		uint32_t c = word(code + off);
		if ((c & 0xffc003ff) == 0x910003fd) return 0; // add x29, sp, #n
		if (is_call(c)) return 1;
	}
	return 0; // it calls nothing
}

// hidden adds the addresses after a call on a part of a stack. It returns how many
// frames has then, or 0 if it can't be sure.
static uint64_t part[8192];
static size_t hidden(size_t n, size_t max, uint64_t from, uint64_t to) {
	mach_vm_size_t got = 0;
	from = (from + 7) & ~7ull;
	if (from >= to) return n;
	if (to - from > sizeof part || mach_vm_read_overwrite(mach_task_self(), from, to - from, (mach_vm_address_t)part, &got) || got != to - from) return 0;
	for (size_t i = 0; i < got / 8; i++) {
		uint64_t at = part[i] & 0x7fffffffffff;
		uint32_t code;
		mach_vm_size_t c = 0;
		if (at < 4096 || at % 4 || mach_vm_read_overwrite(mach_task_self(), at - 4, sizeof code, (mach_vm_address_t)&code, &c) || !is_call(code)) continue;
		if (n == max) return 0;
		frames[n++] = at;
	}
	return n;
}

static struct answer {
	uint64_t at;
	int (*of)(uint64_t);
	int is;
} answers[256];

// switches reports whether a thread is about to go on in another function, as at the
// end of a throw or a longjmp: it has the frame pointer from there already, which the
// code loads from a place that isn't on the stack.
static int switches(uint64_t pc) {
	uint32_t code[48];
	mach_vm_size_t got = 0;
	if (mach_vm_read_overwrite(mach_task_self(), pc - sizeof code, sizeof code, (mach_vm_address_t)code, &got) || got != sizeof code) return 0;
	for (size_t i = sizeof code / sizeof *code; i--;) {
		uint32_t c = code[i], base = c >> 5 & 31;
		if ((c & 0xfffff800) == 0xd65f0800 || (c & 0xfffffc1f) == 0xd65f0000) return 0; // ret: the rest is another function
		int pair = (c & 0xffc00000) == 0xa9400000 && ((c & 31) == 29 || (c >> 10 & 31) == 29), one = (c & 0xffc0001f) == 0xf940001d;
		if ((pair || one) && base != 31 && base != 29) return 1;
	}
	return 0;
}

// Threads often wait in the same functions, so this keeps the answers of one walk.
static int answer(int (*of)(uint64_t), uint64_t at) {
	size_t i = (at >> 2) % (sizeof answers / sizeof *answers);
	if (answers[i].at != at || answers[i].of != of) answers[i] = (struct answer){at, of, of(at)};
	return answers[i].is;
}

static size_t walk(void) {
	memset(answers, 0, sizeof answers);
	size_t n = 0, max = sizeof frames / sizeof *frames - 6;
	task_t self = mach_task_self();
	int missing = 0;
	unseen = running;
	for (size_t i = 0; i < nstopped; i++) {
		thread_identifier_info_data_t id;
		thread_basic_info_data_t used;
		mach_msg_type_number_t c = THREAD_IDENTIFIER_INFO_COUNT, uc = THREAD_BASIC_INFO_COUNT;
		if (n + 8 > max || thread_info(stopped[i], THREAD_IDENTIFIER_INFO, (thread_info_t)&id, &c) ||
		    thread_info(stopped[i], THREAD_BASIC_INFO, (thread_info_t)&used, &uc)) {
			unseen = 1;
			continue;
		}
		uint64_t *head = &frames[n];
		head[0] = id.thread_id;
		// Without system time: a thread that only waits never gets out of the system.
		head[1] = (uint64_t)used.user_time.seconds * 1000000u + (uint64_t)used.user_time.microseconds + 1;
		struct thread t;
		if (state(i, &t)) {
			unseen = 1;
			continue;
		}
		if (never_ran(&t)) continue;
		n += 6;
		frames[n++] = t.pc;
		frames[n++] = t.link & 0x7fffffffffff;
		uint64_t fp = t.fp, first = t.sp, from = t.sp;
		int cut = interrupts(t.pc) || answer(switches, t.pc), skipped = answer(unlinked, t.pc) || answer(unlinked, head[7] - 1);
		head[3] = first;
		for (int depth = 0; fp; depth++) {
			if (depth == 512 || n == max) {
				cut = 1;
				break;
			}
			uint64_t pair[2];
			mach_vm_size_t got = 0; // a bad pointer is an error here, not a crash
			if (mach_vm_read_overwrite(self, fp, sizeof pair, (mach_vm_address_t)pair, &got) || got != sizeof pair) {
				cut = 1;
				break;
			}
			if (skipped) {
				size_t all = hidden(n, max - 1, from, fp);
				if (all) n = all;
				else cut = 1;
			}
			frames[n++] = pair[1] & 0x7fffffffffff; // without a pointer signature
			first = fp, from = fp + 16;
			cut |= interrupts(frames[n - 1]);
			skipped = answer(unlinked, frames[n - 1] - 1);
			if (pair[0] <= fp) {
				cut |= pair[0] != 0; // on another stack
				break;
			}
			fp = pair[0];
		}
		head[4] = 0;
		head[2] = !began(first, head[3], &head[4]) || cut;
		head[5] = (uint64_t)(&frames[n] - head) - 6;
		missing |= head[2] != 0;
	}
	if (unseen) memcpy(&frames[n], (uint64_t[6]){0, 0, 1}, 48), n += 6;
	unseen |= missing;
	return n;
}

static size_t stacks(void) {
	(void)stop_threads(0, 0); // if one can't be stopped, the others still count
	size_t n = walk();
	resume_threads();
	return n;
}

enum { MOST = 64 << 20 };

static struct area {
	uint64_t from, to;
	int used;
} areas[16384];

// add_stack copies a stack from an address on.
static size_t add_stack(unsigned char *out, size_t n, struct thread t, uint64_t from, uint64_t to) {
	t.from = from & ~7ull;
	if (n + sizeof t + (to - t.from) > MOST) return 0;
	t.size = memory_copy(t.from, out + n + sizeof t, to - t.from) & ~7ull;
	memcpy(out + n, &t, sizeof t);
	return t.size ? n + sizeof t + t.size : 0;
}

// copy_stacks stops the threads for a moment and copies their stacks.
static ssize_t copy_stacks(unsigned char *out) {
	size_t nareas = 0, n = 0, most = sizeof areas / sizeof *areas;
	uint64_t mine = (uintptr_t)&nareas;
	struct area a = {0};
	for (int stack; nareas < most && next_area(&a.from, &a.to, &stack);)
		if (stack) areas[nareas++] = a;
	int bad = stop_threads(0, 0) < 0 || running || nareas == most;
	for (size_t i = 0; i < nstopped && !bad; i++) {
		struct thread t = {0};
		if ((bad = state(i, &t) != 0)) break;
		if (never_ran(&t)) continue;
		int stack;
		a.to = t.sp;
		if ((bad = !next_area(&a.from, &a.to, &stack) || t.sp < a.from)) break;
		for (size_t k = 0; k < nareas; k++) areas[k].used |= t.sp >= areas[k].from && t.sp < areas[k].to;
		uint64_t from = t.sp - 128 < a.from ? a.from : t.sp - 128; // the red zone
		t.low = from & ~7ull;
		bad = !(n = add_stack(out, n, t, from, a.to));
	}
	resume_threads();
	for (size_t k = 0; k < nareas && !bad; k++)
		if (!areas[k].used && (mine < areas[k].from || mine >= areas[k].to))
			bad = !(n = add_stack(out, n, (struct thread){.low = areas[k].from}, areas[k].from, areas[k].to));
	return bad ? FAIL("the stacks of the program's threads can't be read") : (ssize_t)n;
}

// threads tries again, as a thread may start or end after the look at the memory.
static ssize_t threads(unsigned char *out) {
	ssize_t n = copy_stacks(out);
	for (int tries = 0; n < 0 && tries < 20; tries++) {
		usleep(1000);
		n = copy_stacks(out);
	}
	return n;
}

// in_use returns which code to avoid a stopped thread is in, or returns to: -1
// is none, and navoid means that it can't tell.
static long in_use(void) {
	size_t end = navoid ? walk() : 0;
	for (uint64_t *t = frames; t < frames + end; t += 6 + t[5])
		for (uint64_t *pc = t + 6; pc < t + 6 + t[5]; pc++)
			for (size_t i = 0; i < navoid; i++) // a call can be a function's last instruction
				if (*pc >= avoid[i].from && *pc <= avoid[i].to) return (long)i;
	return navoid && (unseen || crashes()) ? (long)navoid : -1;
}

static useconds_t longer(useconds_t t) { return t; }
static void take_signal(int sig) { (void)sig; }
static void unwinds_added(const struct mach_header *mh, intptr_t slide) {
	(void)slide;
	unsigned long size = 0, info = 0;
	uint64_t text = (uintptr_t)getsegmentdata((const void *)mh, SEG_TEXT, &size);
	const unsigned char *table = getsectiondata((const void *)mh, SEG_TEXT, "__unwind_info", &info);
	size_t i = 0;
	while (i < nunwinds && unwinds[i].to) i++;
	if (!text || !table || i == sizeof unwinds / sizeof *unwinds) return;
	unwinds[i].from = text, unwinds[i].info = table;
	__atomic_store_n(&unwinds[i].to, text + size, __ATOMIC_RELEASE);
	if (i == nunwinds) __atomic_store_n(&nunwinds, i + 1, __ATOMIC_RELEASE);
}
static void unwinds_removed(const struct mach_header *mh, intptr_t slide) {
	(void)slide;
	for (size_t i = 0; i < nunwinds; i++)
		if (unwinds[i].from == (uintptr_t)mh) __atomic_store_n(&unwinds[i].to, 0, __ATOMIC_RELEASE);
}
static void agent_init(void) {
	if (loaded) return;
	trampoline = (uint64_t)(uintptr_t)dlsym(RTLD_DEFAULT, "_sigtramp") & 0x7fffffffffff;
	_dyld_register_func_for_add_image(image_added);
	_dyld_register_func_for_remove_image(image_removed);
	_dyld_register_func_for_add_image(unwinds_added);
	_dyld_register_func_for_remove_image(unwinds_removed);
}
static void find_spare(struct spare *s) { memset(s, 0, sizeof *s); }
#endif

// ---------------------------------------------------------------- Linux
#ifdef __linux__
#include <link.h>
#include <linux/futex.h>
#include <linux/membarrier.h>
#include <sched.h>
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

static FILE *maps;
static int mem, pagemap;
static uint64_t pages[4096];

static int memory_open(void) {
	if ((mem = open("/proc/thread-self/mem", O_RDONLY | O_CLOEXEC)) < 0) return FAIL("/proc/thread-self/mem: %s", strerror(errno));
	pagemap = open("/proc/thread-self/pagemap", O_RDONLY | O_CLOEXEC);
	if ((maps = fopen("/proc/thread-self/maps", "re"))) return 0;
	int error = errno;
	close(mem);
	close(pagemap);
	return FAIL("/proc/thread-self/maps: %s", strerror(error));
}

static void memory_close(void) {
	fclose(maps);
	close(mem);
	close(pagemap);
}

// next_area goes on to the next writable memory, and says if its pages are
// zero until something uses them. The main thread's stack doesn't count, nor
// do the huge reservations of sanitizers.
static int next_area(uint64_t *from, uint64_t *to, int *blank) {
	char line[512];
	while (fgets(line, sizeof line, maps)) {
		unsigned long a, b, file;
		char perm[5];
		if (sscanf(line, "%lx-%lx %4s %*s %*s %lu", &a, &b, perm, &file) != 4) continue;
		if (perm[1] != 'w' || strstr(line, "[stack]") || b - a >= 1ul << 40) continue;
		*from = a;
		*to = b;
		*blank = perm[3] == 'p' && !file;
		return 1;
	}
	return 0;
}

// memory_next leaves out what nothing has used yet: a sanitizer's reservation
// may be in pieces, each below the limit of next_area.
static int memory_next(uint64_t *from, uint64_t *to) {
	static uint64_t end;
	if (!*to) end = 0;
	for (;;) {
		if (*to >= end) {
			int blank;
			if (!next_area(from, to, &blank)) return 0;
			if (!blank) return 1;
			end = *to;
			*to = *from;
		}
		*from = *to;
		*to = end;
		uint64_t n = (end - *from) / page_size, i = 0, j;
		if (n > sizeof pages / sizeof *pages) n = sizeof pages / sizeof *pages;
		ssize_t got = pread(pagemap, pages, n * sizeof *pages, (off_t)(*from / page_size * sizeof *pages));
		if (got < (ssize_t)sizeof *pages) return 1;
		n = (uint64_t)got / sizeof *pages;
		while (i < n && !(pages[i] >> 62)) i++; // in memory, or swapped out
		for (j = i; j < n && pages[j] >> 62;) j++;
		*to = *from + j * page_size;
		*from += i * page_size;
		if (i < n) return 1;
	}
}

// memory_copy reads through the kernel: the program may free the memory
// meanwhile.
static uint64_t memory_copy(uint64_t at, void *to, uint64_t n) {
	ssize_t got = pread(mem, to, n, (off_t)at);
	return got > 0 ? (uint64_t)got : 0;
}

static void *real(const char *name);

typedef int each(struct dl_phdr_info *, size_t, void *);

static int (*loader)(each *, void *);

// The program may list the modules in a signal handler, where nothing can be
// looked up. A sanitizer does before this has run.
__attribute__((constructor)) static void find_loader(void) { loader = (int (*)(each *, void *))real("dl_iterate_phdr"); }

// iterate is dl_iterate_phdr without the files of patches.
static int iterate(each *f, void *data) {
	if (!loader) find_loader();
	return loader(f, data);
}

#ifdef LATE
static void find_spare(struct spare *s) { memset(s, 0, sizeof *s); }
#else
// It comes out of each thread's stack, so it can't be large. The first byte
// puts it among the thread-locals with an initial value.
static __thread char spare_mem[2048] __attribute__((aligned(64), tls_model("initial-exec"))) = {1};

static int own_image(struct dl_phdr_info *info, size_t size, void *arg) {
	(void)size;
	struct spare *s = arg;
	uint64_t self = (uint64_t)(uintptr_t)&prog, tls = 0;
	int mine = 0;
	for (int i = 0; i < info->dlpi_phnum; i++) {
		const ElfW(Phdr) *p = &info->dlpi_phdr[i];
		uint64_t a = info->dlpi_addr + p->p_vaddr;
		if (p->p_type == PT_LOAD && self >= a && self < a + p->p_memsz) mine = 1;
		if (p->p_type == PT_TLS) tls = a;
	}
	if (mine) s->image = tls;
	return mine;
}

static void find_spare(struct spare *s) {
	s->here = (uint64_t)(uintptr_t)spare_mem;
	s->offset = s->here - (uint64_t)(uintptr_t)__builtin_thread_pointer();
	iterate(own_image, s);
	uint64_t start = s->image & ~(page_size - 1);
	if (s->image && !mprotect((void *)start, s->image + sizeof spare_mem - start, PROT_READ | PROT_WRITE)) s->size = sizeof spare_mem;
}
#endif

static int find_program(struct hello *h) {
	iterate(first_object, &prog);
	h->exe = prog.lo;
	h->slide = prog.slide;
	return 0;
}

static void which_file(struct knock *k) {
	struct stat st;
	int fd = open("/proc/self/exe", O_RDONLY | O_CLOEXEC), failed = fstat(fd, &st);
	close(fd);
	if (failed) return;
	k->dev = st.st_dev, k->ino = st.st_ino, k->size = (uint64_t)st.st_size;
	k->changed = (uint64_t)st.st_mtim.tv_sec * 1000000000u + (uint64_t)st.st_mtim.tv_nsec;
}

// ThreadSanitizer takes its own mmap for a write to all of that memory.
static void *map(uint64_t at, uint64_t size) {
	void *p = (void *)syscall(SYS_mmap, at, size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED_NOREPLACE, -1, 0L);
	if (p == (void *)at) return p;
	if (p != MAP_FAILED) munmap(p, size), errno = EEXIST; // an old kernel
	return 0;
}

static void *map_at(uint64_t at, uint64_t size) {
	return self.pool && at < self.pool + POOL_SIZE && self.pool < at + size ? 0 : map(at, size);
}

// make_pool gives a program that is too large for a jump a pool near its start.
// The pool gets its memory when something is written there: the program may lock
// all that it has, or have a limit.
static int make_pool(struct hello *h) {
	uint64_t at;
	if (pool_near(prog.lo, prog.hi, POOL_SIZE, 0, 0, &at) && pool_near(prog.lo, prog.lo, POOL_SIZE, 0, 0, &at)) return -1;
	munmap((void *)at, POOL_SIZE);
	h->pool = at;
	return 0;
}

enum { PIECE = PAGE_MAX_SIZE };
static unsigned char mapped_piece[POOL_SIZE / PIECE];

static int fill_pool(uint64_t at, uint64_t n) {
	if (at - self.pool >= POOL_SIZE || !n) return 0;
	for (uint64_t i = (at - self.pool) / PIECE; i <= (at + n - 1 - self.pool) / PIECE; i++) {
		if (mapped_piece[i]) continue;
		if (!map(self.pool + i * PIECE, PIECE)) return errno == EEXIST ? FAIL(OCCUPIED) : no_memory();
		mapped_piece[i] = 1;
	}
	return 0;
}

static void drop_pool(void) {
	for (uint64_t i = 0; i < sizeof mapped_piece; i++)
		if (mapped_piece[i]) munmap((void *)(self.pool + i * PIECE), PIECE);
	memset(mapped_piece, 0, sizeof mapped_piece);
}

static uint64_t thread_pointer(void) {
	uint64_t v;
#if defined(__x86_64__)
	__asm__("mov %%fs:0, %0" : "=r"(v));
#else
	__asm__("mrs %0, tpidr_el0" : "=r"(v));
#endif
	return v;
}

static int add_image(struct dl_phdr_info *info, size_t size, void *arg) {
	struct image im = {.slide = info->dlpi_addr};
	struct span s = {0};
	first_object(info, size, &s);
	im.lo = s.lo, im.hi = s.hi;
	if (size >= offsetof(struct dl_phdr_info, dlpi_tls_data) + sizeof info->dlpi_tls_data) {
		im.tls_module = info->dlpi_tls_modid;
		if (info->dlpi_tls_data) im.tls_offset = (uint64_t)(uintptr_t)info->dlpi_tls_data - thread_pointer();
	}
	(*(each_image **)arg)(&im, info->dlpi_name);
	return 0;
}

static void each_loaded(each_image *f) { iterate(add_image, &f); }

static int read_counts(struct dl_phdr_info *info, size_t size, void *arg) {
	if (size >= offsetof(struct dl_phdr_info, dlpi_subs) + sizeof info->dlpi_subs) memcpy(arg, &info->dlpi_adds, 2 * sizeof(uint64_t));
	return 1;
}

static uint64_t adds(void) {
	uint64_t n[2] = {0};
	iterate(read_counts, n);
	return n[0];
}

static uint64_t moves(void) {
	uint64_t n[2] = {0};
	iterate(read_counts, n);
	return n[0] + n[1];
}

static int not_executable(const char *what) {
	return errno == EACCES || errno == EPERM ? FAIL("%s", FORBIDDEN) : FAIL("%s: %s", what, strerror(errno));
}

static int make_exec(uint64_t addr, uint64_t len) {
	if (mprotect((void *)addr, len, PROT_READ | PROT_EXEC)) return not_executable("mprotect rx");
	__builtin___clear_cache((char *)addr, (char *)addr + len);
	return 0;
}

// Files that patches are mapped from. The loader doesn't know them, and newer
// sanitizers only ask it for the names of functions.
struct mapped {
	struct mapped *next;
	unsigned n; // with those behind it
	ElfW(Addr) base;
	ElfW(Phdr) code;
	char path[];
};
static struct mapped *mapped;

static void show(uint64_t at, uint64_t len, uint64_t off, const char *path) {
	size_t size = sizeof(struct mapped) + strlen(path) + 1;
	struct mapped *m = mmap(0, size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	if (m == MAP_FAILED) return;
	strcpy(m->path, path);
	m->code = (ElfW(Phdr)){.p_type = PT_LOAD, .p_flags = PF_R | PF_X, .p_offset = off, .p_vaddr = off, .p_paddr = off, .p_filesz = len, .p_memsz = len, .p_align = page_size};
	m->base = at - off;
	m->next = mapped;
	m->n = mapped ? mapped->n + 1 : 1;
	__atomic_store_n(&mapped, m, __ATOMIC_RELEASE);
}

// from_file returns 1 if the memory is lost.
static int from_file(uint64_t at, uint64_t len, uint64_t off, const char *path) {
	int fd = open(path, O_RDONLY | O_CLOEXEC);
	if (fd < 0) return FAIL("%s: %s", strerror(errno), path);
	void *p = mmap(0, len, PROT_READ | PROT_EXEC, MAP_PRIVATE, fd, (off_t)off); // fails on a noexec file system
	int rc = p == MAP_FAILED ? FAIL("%s: %s", strerror(errno), path) : 0;
	if (!rc) munmap(p, len);
	if (!rc && mmap((void *)at, len, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_FIXED, fd, (off_t)off) == MAP_FAILED) {
		rc = FAIL("mmap: %s", strerror(errno));
		p = mmap((void *)at, len, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED, -1, 0);
		if (p == MAP_FAILED) rc = 1;
	}
	if (!rc) show(at, len, off, path);
	close(fd);
	return rc;
}

// x86 requires every core to serialize before it runs code another core wrote.
static void sync_cores(void) {
#ifdef MEMBARRIER_CMD_PRIVATE_EXPEDITED_SYNC_CORE
	syscall(SYS_membarrier, MEMBARRIER_CMD_PRIVATE_EXPEDITED_SYNC_CORE, 0, 0);
#endif
}

// The program may have made its own code writable. This adds 0 to it, and opens
// no file, whose number the program could notice.
static int is_writable(uint64_t page) {
	static uint32_t nobody;
	return syscall(SYS_futex, &nobody, FUTEX_WAKE_OP | FUTEX_PRIVATE_FLAG, 0, 0, page, FUTEX_OP(FUTEX_OP_ADD, 0, FUTEX_OP_CMP_EQ, 0)) >= 0;
}

static uint64_t opened[2 * 3 * 8192]; // pages that weren't writable
static size_t nopened;

static int open_page(uint64_t page) {
	int was = is_writable(page);
	if (UNLOCKED(mprotect, (void *)page, page_size, PROT_READ | PROT_WRITE | PROT_EXEC)) return -1;
	if (!was) opened[nopened++] = page;
	return 0;
}

static void close_pages(void) {
	while (nopened) (void)UNLOCKED(mprotect, (void *)opened[--nopened], page_size, PROT_READ | PROT_EXEC);
}

// write_plan runs with every other thread stopped. But they go on at once if
// hotcraft has stopped them and is killed now. So on x86, a function whose jump
// isn't complete yet begins with a jump to itself, which holds them.
static int write_plan(void) {
	for (size_t i = 0; i < nplan; i++) {
		uint64_t page = plan[i].at & ~(page_size - 1), last = (plan[i].at + jumps[i][7] - 1) & ~(page_size - 1);
		if (!open_page(page) && !open_page(last)) continue;
		int why = errno;
		(void)fail_still(why == EACCES || why == EPERM ? FORBIDDEN : why == ENOMEM ? "the program can't get more memory" : "mprotect rwx: error %d", why);
		close_pages();
		return -1;
	}
#ifdef __x86_64__
	typedef uint16_t __attribute__((aligned(1), may_alias)) two;
	for (size_t i = 0; i < nplan; i++) *(volatile two *)plan[i].at = 0xfeeb;
	sync_cores();
	for (size_t i = 0; i < nplan; i++) memcpy((char *)plan[i].at + 2, jumps[i] + 2, jumps[i][7] - 2);
	sync_cores();
	for (size_t i = 0; i < nplan; i++) *(volatile two *)plan[i].at = *(two *)jumps[i];
#else
	for (size_t i = 0; i < nplan; i++) {
		uint32_t jump;
		memcpy(&jump, jumps[i], JUMP_SIZE);
		*(volatile uint32_t *)plan[i].at = jump;
	}
#endif
	close_pages();
	for (size_t i = 0; i < nplan; i++) __builtin___clear_cache((char *)plan[i].at, (char *)plan[i].at + jumps[i][7]);
	sync_cores();
	return 0;
}

static int write_data(uint64_t at, const unsigned char *src, size_t n, int prot, uint64_t page) {
	uint64_t start = at & ~(page - 1), end = (at + n + page - 1) & ~(page - 1);
	if (!(prot & PROT_WRITE) && mprotect((void *)start, end - start, prot | PROT_WRITE)) return FAIL("mprotect rw: %s", strerror(errno));
	memcpy((void *)at, src, n);
	if (!(prot & PROT_WRITE)) mprotect((void *)start, end - start, prot);
	return 0;
}

// Threads are stopped with a signal: each one reports where it was and
// waits in the handler. That needs a signal that no thread blocks or waits for.
// The C library keeps LIBCS for itself (glibc for setuid) and leaves it out of
// every set, even a full one, and debuggers don't stop at it.
enum { LIBCS = 33 };
static int stop_sig; // LIBCS, but SIGURG in a fork
static volatile uint32_t gen, parked, reporting;
static volatile uint64_t park_pc[MANY];
static ucontext_t *volatile park_uc[MANY];
static volatile pid_t park_tid[MANY];
static volatile uint64_t park_own[MANY];
static pid_t stopped[MANY];
static size_t nstopped;
static struct wait {
	uint64_t pc, set; // where a thread is in rt_sigtimedwait without a limit, or 0
} calls[MANY];

static long futex(volatile uint32_t *a, int op, uint32_t v, const struct timespec *t) {
	return syscall(SYS_futex, a, op | FUTEX_PRIVATE_FLAG, v, t, 0, 0);
}

static void (*volatile libcs)(int, siginfo_t *, void *); // the C library's handler of LIBCS

static void on_stop(int sig, siginfo_t *si, void *uc_) {
	if (si->si_code != SI_QUEUE || si->si_pid != getpid()) {
		if (sig == LIBCS && libcs) libcs(sig, si, uc_);
		return;
	}
	int saved = errno;
	// The signal says which stop it belongs to. If that one is over, the
	// thread has nothing to wait for.
	uint32_t g = (uint32_t)si->si_value.sival_int;
	__atomic_fetch_add(&reporting, 1, __ATOMIC_SEQ_CST);
	if (__atomic_load_n(&gen, __ATOMIC_SEQ_CST) != g) {
		__atomic_fetch_sub(&reporting, 1, __ATOMIC_SEQ_CST);
		return;
	}
	struct wait w = calls[(uint64_t)(uintptr_t)si->si_value.sival_ptr >> 32];
	ucontext_t *uc = uc_;
#if defined(__x86_64__)
	uint64_t pc = (uint64_t)uc->uc_mcontext.gregs[REG_RIP];
#else
	uint64_t pc = uc->uc_mcontext.pc;
#endif
	uint32_t slot = __atomic_fetch_add(&parked, 1, __ATOMIC_SEQ_CST) & 0xffff;
	if (slot < MANY) {
		park_pc[slot] = pc;
		park_uc[slot] = uc;
		park_tid[slot] = (pid_t)syscall(SYS_gettid);
		park_own[slot] = (uint64_t)(uintptr_t)pthread_self();
	}
	__atomic_fetch_add(&parked, 0x10000, __ATOMIC_SEQ_CST); // the high half counts finished reports
	__atomic_fetch_sub(&reporting, 1, __ATOMIC_SEQ_CST);
	while (__atomic_load_n(&gen, __ATOMIC_SEQ_CST) == g) futex(&gen, FUTEX_WAIT, g, 0);
	// The program may take a sigwaitinfo that fails for a signal, so it goes on waiting.
#if defined(__x86_64__)
	greg_t *regs = uc->uc_mcontext.gregs;
	if (w.pc == pc && regs[REG_RAX] == -EINTR && (uint64_t)regs[REG_RDI] == w.set) regs[REG_RAX] = SYS_rt_sigtimedwait, regs[REG_RIP] -= 2;
#else
	mcontext_t *m = &uc->uc_mcontext;
	if (w.pc == pc && (int64_t)m->regs[0] == -EINTR && m->regs[8] == SYS_rt_sigtimedwait) m->regs[0] = w.set, m->pc -= 4;
#endif
	errno = saved;
}

static void resume_threads(void) {
	__atomic_fetch_add(&gen, 1, __ATOMIC_SEQ_CST);
	futex(&gen, FUTEX_WAKE, INT32_MAX, 0);
	nstopped = 0;
	still = 0;
}

static int open_tasks(void) {
	return (int)syscall(SYS_openat, AT_FDCWD, "/proc/self/task", O_RDONLY | O_DIRECTORY | O_CLOEXEC);
}

struct dirent64_raw {
	uint64_t ino;
	int64_t off;
	unsigned short len;
	unsigned char type;
	char name[];
};

// longer: each try may end calls such as epoll_wait early.
static useconds_t longer(useconds_t t) { return t < 64000 ? 2 * t : t; }

static void nap(void) {
	struct timespec ts = {0, 20000};
	syscall(SYS_nanosleep, &ts, 0);
}

static char about[32768]; // a thread, from the system

// read_about reads one of the files about a thread. It returns 0 if there is none, or UNLISTED.
static long read_about(pid_t tid, const char *file) {
	char path[64], *o = path, digits[12];
	int n = 0;
	for (const char *c = "/proc/self/task/"; *c;) *o++ = *c++;
	do digits[n++] = (char)('0' + tid % 10);
	while (tid /= 10);
	while (n) *o++ = digits[--n];
	for (*o++ = '/'; (*o++ = *file++);) {}
	int fd = (int)syscall(SYS_openat, AT_FDCWD, path, O_RDONLY | O_CLOEXEC);
	if (fd < 0) return errno == ENOENT || errno == ESRCH ? 0 : UNLISTED;
	long got = syscall(SYS_read, fd, about, sizeof about - 1);
	syscall(SYS_close, fd);
	about[got > 0 ? got : 0] = 0;
	return got > 0 ? got : 0;
}

static int readable(uint64_t at) {
	return !syscall(SYS_rt_sigprocmask, -1, at, 0, 8) || errno != EFAULT; // it reads first, and then does nothing
}

// has_room reports whether there is memory for a signal below sp. The main
// thread's stack grows if it has to.
static int has_room(uint64_t sp) {
	uint64_t size = getauxval(AT_MINSIGSTKSZ), can = 0, may = 0;
#ifdef __x86_64__
	// The 8 KB for AMX are needed only if the program has asked for it.
	syscall(SYS_arch_prctl, 0x1021, &can); // ARCH_GET_XCOMP_SUPP
	syscall(SYS_arch_prctl, 0x1022, &may); // ARCH_GET_XCOMP_PERM
#endif
	size = (size ? size : 4096) - ((can & ~may) >> 18 & 1) * 8192 + 1024; // and for on_stop
	for (uint64_t at = (sp - size) & ~(page_size - 1); at < sp; at += page_size)
		if (!readable(at)) return 0;
	return 1;
}

static int main_safe; // whether the main thread has a stack of its own for signals

static void see_main(void) {
	stack_t st;
	main_safe = !sigaltstack(0, &st) && !(st.ss_flags & SS_DISABLE);
}

// filters tells how the thread's system calls are restricted, from its status:
// the mode and the number of filters. Some may be there from the start.
static uint64_t filters(void) {
	const char *mode = strstr(about, "\nSeccomp:\t"), *n = strstr(about, "\nSeccomp_filters:\t");
	return (mode ? strtoull(mode + 10, 0, 10) << 32 : 0) + (n ? strtoull(n + 18, 0, 10) : 0);
}

static volatile uint64_t our_filters; // of the agent's thread

static void see_filters(void) { our_filters = read_about((pid_t)syscall(SYS_gettid), "status") > 0 ? filters() : 0; }

static int active; // whether that thread goes on by itself, as soon as there is a CPU for it

static int has(uint64_t set, int sig) { return set >> (sig - 1) & 1; }

// set_at reads a set of signals. Another thread may free that memory meanwhile.
static uint64_t set_at(uint64_t at) {
	uint64_t set = ~0ull;
	int fd = (int)syscall(SYS_openat, AT_FDCWD, "/proc/thread-self/mem", O_RDONLY | O_CLOEXEC);
	if (fd < 0) return set;
	if (syscall(SYS_pread64, fd, &set, sizeof set, at) != sizeof set) set = ~0ull;
	syscall(SYS_close, fd);
	return set;
}

// The signal for the thread that check_thread has looked at last, and its place in
// calls. Compilers don't expect that clone changes these.
static volatile int fits, first, runs;
static volatile struct wait waiting_at;
static volatile pid_t small[64]; // threads that had no room for a signal
static volatile uint32_t nsmall;

// check_thread tells whether a signal stops a thread at once.
enum { READY = 0, ENDED = 2, WORKER };
static int check_thread(pid_t tid, const struct redirect *r, size_t n) {
	fits = stop_sig, waiting_at.pc = 0, runs = 0;
	long got = read_about(tid, "status");
	if (got <= 0) return got ? UNLISTED : ENDED;
	const char *at = strstr(about, "\nState:\t");
	if (!at) return UNLISTED;
	if (at[8] == 'Z' || at[8] == 'X') return ENDED;
	active = at[8] == 'R' || at[8] == 'D';
	if (at[8] == 'D') return SLOW;
	at = strstr(at, "\nSigBlk:\t");
	if (!at) return UNLISTED;
	uint64_t closed_to = strtoull(at + 9, 0, 16);
	if (has(closed_to, LIBCS)) {
		got = read_about(tid, "stat");
		if (got <= 0) return got ? UNLISTED : ENDED;
		at = strrchr(about, ')'); // the end of the name, the second of the fields
		for (int field = 2; at && field < 9; field++) at = strchr(at + 1, ' ');
		return at && strtoull(at, 0, 10) & 0x10 ? WORKER : DEAF; // PF_IO_WORKER: the kernel's own, for io_uring
	}
	if (filters() > our_filters) return FILTERED; // on_stop makes calls too
	char *last = read_about(tid, "syscall") > 0 ? strrchr(about, ' ') : 0;
	if (!last) { // so its stack isn't known
		runs = 1;
		return has(closed_to, stop_sig) ? DEAF : READY;
	}
	uint64_t pc = strtoull(last, 0, 16);
	char *arg = about;
	if (strtoull(arg, &arg, 10) == SYS_rt_sigtimedwait) { // the system doesn't list what it waits for as blocked
		uint64_t set = strtoull(arg, &arg, 16), wanted = set_at(set);
		if (has(wanted, LIBCS)) return DEAF;
		closed_to |= wanted;
		strtoull(arg, &arg, 16);
		if (!strtoull(arg, 0, 16)) waiting_at.set = set, waiting_at.pc = pc;
	}
	if (has(closed_to, stop_sig)) fits = LIBCS;
	*last = 0;
	if (inside(pc, r, n) && inside(pc - 2, r, n)) return HERE; // after the call, or once more at it
	return (main_safe && tid == getpid()) || has_room(strtoull(strrchr(about, ' '), 0, 16)) ? READY : SMALL;
}

// may_stop is for a thread that hasn't stopped: one that had no room and runs now
// may still have none.
static int may_stop(pid_t tid, const struct redirect *r, size_t n) {
	int rc = check_thread(tid, r, n);
	if (rc != SMALL && (rc || !runs)) return rc;
	for (size_t i = 0; i < 64; i++)
		if (small[i] == tid) return SMALL;
	if (rc) small[nsmall++ % 64] = tid;
	return rc;
}

// alive counts the stopped threads that still exist: one may end between
// the signal and its report.
static size_t alive(pid_t pid) {
	size_t n = 0;
	for (size_t i = 0; i < nstopped; i++)
		if (!syscall(SYS_tgkill, pid, stopped[i], 0)) n++;
	return n;
}

static int ask_to_stop(pid_t pid, pid_t tid) {
	if (nstopped == MANY) return CROWDED;
	siginfo_t si;
	memset(&si, 0, sizeof si);
	si.si_code = SI_QUEUE;
	si.si_pid = pid;
	si.si_uid = getuid();
	si.si_value.sival_ptr = (void *)(uintptr_t)(gen | (uint64_t)nstopped << 32);
	calls[nstopped] = waiting_at;
	if (!nstopped) stopped_since = now_ns();
	if (syscall(SYS_rt_tgsigqueueinfo, pid, tid, fits, &si)) return errno == ESRCH ? 0 : SLOW;
	stopped[nstopped++] = tid;
	return 0;
}

static uint32_t reports(void) { return __atomic_load_n(&parked, __ATOMIC_SEQ_CST) >> 16; }

static pid_t workers[MANY];
static size_t nworkers;

// each_thread goes through the list of threads, and waits a little for one that
// can't be stopped just now. It only looks, or stops them.
static int each_thread(int stop, const struct redirect *r, size_t n) {
	pid_t pid = getpid(), me = (pid_t)syscall(SYS_gettid);
	static char buf[32768];
	int fd = open_tasks(), rc = 0;
	if (fd < 0) return UNLISTED;
	see_filters();
	nworkers = 0;
	for (long got; !rc && (got = syscall(SYS_getdents64, fd, buf, sizeof buf)) > 0;)
		for (long o = 0; !rc && o < got;) {
			struct dirent64_raw *d = (void *)(buf + o);
			o += d->len;
			pid_t tid = (pid_t)strtoull(d->name, 0, 10);
			size_t i = 0;
			while (i < nstopped && stopped[i] != tid) i++;
			if (!tid || tid == me || i < nstopped) continue;
			uint64_t begun = now_ns();
			while ((rc = may_stop(tid, r, n)) && rc != ENDED && rc != WORKER && now_ns() - begun < (active ? 200000000u : 20000000u)) nap();
			if (rc == WORKER && nworkers < MANY) workers[nworkers++] = tid;
			if (rc == ENDED || rc == WORKER) rc = 0;
			else if (!rc && stop) rc = ask_to_stop(pid, tid);
		}
	syscall(SYS_close, fd);
	return rc;
}

// all_stopped reports whether there is no other thread. The list alone doesn't
// tell: the system leaves some out if one ends meanwhile.
static int all_stopped(void) {
	int main_ended = check_thread(getpid(), 0, 0) == ENDED; // then it stays in the list
	const char *at = read_about(getpid(), "status") > 0 ? strstr(about, "\nThreads:\t") : 0;
	size_t want = at ? strtoull(at + 10, 0, 10) : 0;
	for (size_t i = 0; i < nworkers; i++)
		if (check_thread(workers[i], 0, 0) != WORKER) return 0;
	return want == 1 + reports() + nworkers + main_ended;
}

#ifdef __x86_64__
// find_stack returns where the memory of a thread's stack begins, at sp or above, or 0.
// A stack that is full ends in a guard above sp, and the main thread's only grows
// when it's used.
static uint64_t find_stack(uint64_t sp, int main) {
	unsigned char in;
	for (int n = 0; n < 2048; n++, sp = (sp & ~(page_size - 1)) + page_size) {
		if (readable(sp)) return sp;
		if (!main && syscall(SYS_mincore, sp & ~(page_size - 1), 1, &in) && errno == ENOMEM) return 0;
	}
	return 0;
}

// beneath tells whether a stopped thread comes back to where a jump goes: a signal
// handler interrupted it there, or a call returns there. Any such address on a stack
// counts. It does what return_linux.go does from outside.
static int beneath(size_t i, const struct redirect *r, size_t n) {
	enum { STACKS = 64, SEEN = 1024 };
	static uint64_t seen[SEEN][2], left; // what other threads' stacks have shown
	static size_t nseen;
	uint64_t low = ~0ull, high = 0, from[STACKS] = {(uint64_t)park_uc[i]->uc_mcontext.gregs[REG_RSP]};
	size_t stacks = 1;
	if (!n) return 0;
	if (!i) nseen = 0, left = 64 << 20;
	for (size_t j = 0; j < n; j++) {
		if (r[j].at < low) low = r[j].at;
		if (r[j].at + 8 > high) high = r[j].at + 8;
	}
	for (size_t s = 0; s < stacks; s++) {
		uint64_t first = find_stack(from[s] & ~7ull, park_tid[i] == getpid());
		if (!first) return UNSEEN;
		uint64_t end = park_own[i] > first ? park_own[i] : ~0ull, at = first;
		for (; at < end; at += 8) {
			if (at == first || !(at & (page_size - 1))) {
				size_t j = 0;
				while (j < nseen && at - seen[j][0] >= seen[j][1] - seen[j][0]) j++;
				if (j < nseen || !readable(at)) break;
				if (left < page_size) return UNSEEN;
				left -= page_size;
			}
			uint64_t v = *(uint64_t *)at, *w = (uint64_t *)at;
			if (v > low && v < high && inside(v, r, n) && !crash_at(at)) return HERE;
			// The last of the registers that the kernel keeps for a handler: rsp, rip, flags, segments.
			if ((v & 0xffff) != 0x33 || at - first < 21 * 8 || (w[-1] & 0x202) != 0x202 || w[-1] >> 22) continue;
			if (stacks == STACKS) return UNSEEN;
			from[stacks++] = w[-3];
			if (first - w[-21] < w[-19] && w[-21] + w[-19] < end) end = w[-21] + w[-19]; // the handler has a stack of its own
		}
		if (nseen < SEEN) seen[nseen][0] = first, seen[nseen++][1] = at;
	}
	return 0;
}
#else
static int beneath(size_t i, const struct redirect *r, size_t n) { // no thread comes back into the middle of one instruction
	(void)i, (void)r, (void)n;
	return 0;
}
#endif

struct action {
	void (*handler)(int, siginfo_t *, void *);
	unsigned long flags;
	void (*restorer)(void);
	uint64_t mask;
};
static struct action stop_action;

// armed reports whether the signals are the agent's. The C library sets its own
// handler when the program starts its first thread, and refuses to set this one.
static int armed(void) {
	struct sigaction sa;
	struct action is;
	if (stop_sig != LIBCS && (sigaction(stop_sig, 0, &sa) || sa.sa_sigaction != on_stop)) return 0;
	if (!stop_action.handler || syscall(SYS_rt_sigaction, LIBCS, 0, &is, 8)) return 0;
	if (is.handler == on_stop) return 1;
	libcs = (uintptr_t)is.handler > 1 ? is.handler : 0;
	return !syscall(SYS_rt_sigaction, LIBCS, &stop_action, 0, 8);
}

// A fork with one thread may rely on the number that its next file gets, so
// another one with files of its own looks at that thread.
static int look_at_first(void *arg) {
	(void)arg;
	see_filters();
	first = may_stop(getpid(), 0, 0);
	return 0;
}

// stop_threads: as on macOS, nothing may take a lock until resume_threads,
// so it lists threads with raw system calls instead of opendir.
static int stop_threads(const struct redirect *r, size_t n) {
	pid_t pid = getpid();
	if (!armed()) return DEAF; // the signal would end the program
	still = 1;
	stopped_since = now_ns();
	// A slow thread may still report for the last stop, and would count for this one.
	for (uint64_t give_up = now_ns() + 1000000000u; __atomic_load_n(&reporting, __ATOMIC_SEQ_CST); nap())
		if (now_ns() > give_up) return SLOW;
	__atomic_store_n(&parked, 0, __ATOMIC_SEQ_CST);
	if (stop_sig == SIGURG && pid != (pid_t)syscall(SYS_gettid)) {
		static char stack[65536] __attribute__((aligned(16)));
		first = SLOW;
		clone(look_at_first, stack + sizeof stack, CLONE_VM | CLONE_SIGHAND | CLONE_THREAD | CLONE_VFORK, 0);
		if (first != READY && first != ENDED) return first;
		// It stands still before this one opens any.
		if (first == READY && !ask_to_stop(pid, pid) && nstopped) {
			for (uint64_t give_up = now_ns() + 100000000u; !reports() && now_ns() < give_up;) nap();
			int no = reports() ? 0 : check_thread(pid, r, n);
			if (no == ENDED) nstopped = 0;
			else if (no) return no;
		}
	}
	// The signal ends calls such as epoll_wait early, so none gets it if one can't be stopped.
	int rc = each_thread(0, r, n);
	for (uint64_t give_up = now_ns() + 1000000000u; !rc;) {
		size_t before = nstopped;
		if ((rc = each_thread(1, r, n))) {
			if (rc == DEAF) rc = SLOW; // it waits for one that has stopped, or it would have been seen before
			break;
		}
		if (nstopped > before) give_up = now_ns() + 1000000000u;
		for (int i = 1; reports() < nstopped; i++) {
			// A thread that has reported can't end, so this counts right.
			if (i % 50 == 0 && reports() >= alive(pid)) break;
			if (now_ns() > give_up) return SLOW; // or it blocked the signal just now
			nap();
		}
		if (all_stopped()) break;
		if (now_ns() > give_up) return SLOW;
	}
	for (size_t i = 0; !rc && i < reports(); i++)
		rc = inside(park_pc[i], r, n) ? HERE : beneath(i, r, n);
	return rc;
}

static long in_use(void) { return -1; }

// expose stops every other thread until hotcraft, which reads their stacks from
// outside, says OP_THAW or is gone. It replies with the id of each thread, its
// registers, by their numbers in DWARF, its program counter, and where it keeps
// its own data.
#if defined(__x86_64__)
enum { REGS = 17 };
static const int dwarf[REGS] = {REG_RAX, REG_RDX, REG_RCX, REG_RBX, REG_RSI, REG_RDI, REG_RBP, REG_RSP, REG_R8,
				REG_R9,	 REG_R10, REG_R11, REG_R12, REG_R13, REG_R14, REG_R15, REG_RIP};
#else
enum { REGS = 33 };
#endif
static uint64_t exposed[MANY][2 + REGS];

static int expose(int fd) {
	int busy;
	uint64_t give_up = now_ns() + 1000000000u;
	for (useconds_t t = 1000; (busy = stop_threads(0, 0)) && busy != CROWDED && busy != FILTERED && now_ns() < give_up; usleep(t), t = longer(t)) resume_threads();
	int failed = busy ? say(busy) : 0;
	size_t n = failed ? 0 : __atomic_load_n(&parked, __ATOMIC_SEQ_CST) & 0xffff;
	if (n > MANY) n = MANY;
	for (size_t i = 0; i < n; i++) {
		mcontext_t *m = &park_uc[i]->uc_mcontext;
		exposed[i][0] = (uint64_t)park_tid[i];
		exposed[i][1 + REGS] = park_own[i];
#if defined(__x86_64__)
		for (int r = 0; r < REGS; r++) exposed[i][1 + r] = (uint64_t)m->gregs[dwarf[r]];
#else
		memcpy(&exposed[i][1], m->regs, 31 * 8);
		exposed[i][32] = m->sp;
		exposed[i][33] = m->pc;
#endif
	}
	uint32_t head[2];
	int rc = reply(fd, failed, exposed, (uint32_t)(n * sizeof *exposed));
	if (!rc && !failed) rc = read_full(fd, head, sizeof head);
	resume_threads();
	return rc || failed ? rc : reply(fd, 0, 0, 0);
}

static int unused(int sig) {
	struct sigaction sa;
	return !sigaction(sig, 0, &sa) && (sa.sa_handler == SIG_DFL || sa.sa_sigaction == on_stop);
}

static void take_signal(int sig) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = on_stop;
	sa.sa_flags = SA_SIGINFO | SA_RESTART | SA_ONSTACK;
	sigfillset(&sa.sa_mask);
	if (unused(sig)) sigaction(stop_sig = sig, &sa, 0);
}

// prepare_signal has the C library set a handler, to see how it comes back from one.
static void prepare_signal(void) {
	if (stop_sig) return;
	for (int n = SIGRTMAX - 3; !stop_sig && n >= SIGRTMIN; n--) take_signal(n);
	if (!stop_sig || syscall(SYS_rt_sigaction, stop_sig, 0, &stop_action, 8)) return;
	signal(stop_sig, SIG_DFL);
	stop_action.handler = on_stop; // a sanitizer may have put another before it
	stop_action.mask = ~0ull;
	stop_sig = LIBCS;
}

static void agent_init(void) {
#ifdef MEMBARRIER_CMD_REGISTER_PRIVATE_EXPEDITED_SYNC_CORE
	syscall(SYS_membarrier, MEMBARRIER_CMD_REGISTER_PRIVATE_EXPEDITED_SYNC_CORE, 0, 0);
#endif
	prepare_signal();
}
#endif

// ---------------------------------------------------------------- thread-locals
// The loader can't add to the thread-locals of threads that run. Those that a
// patch adds are in a block of memory that each thread gets when it first uses
// one. Blocks stay in the list when their thread ends, for the next one.
#define TLS_SIZE (256u << 10)
#define TLS_HEAD 4096

struct block {
	struct block *next;
	uint64_t owner; // 0 if none
	uint64_t pid, rounds;
};

static unsigned char tls_image[TLS_SIZE]; // what a new block holds
static uint64_t tls_used;
static struct block *blocks;

#define block_data(b) ((uint64_t)(uintptr_t)(b) + TLS_HEAD)

static int add_thread_local(uint64_t at, const void *p, uint64_t n) {
	if (at + n > TLS_SIZE) return FAIL("the memory for new thread-locals is full");
	memcpy(tls_image + at, p, n);
	if (at + n > tls_used) __atomic_store_n(&tls_used, at + n, __ATOMIC_SEQ_CST);
	// A thread that gets its block now either finds the new size or is in the list.
	for (struct block *b = __atomic_load_n(&blocks, __ATOMIC_SEQ_CST); b; b = b->next) memcpy((void *)(uintptr_t)(block_data(b) + at), p, n);
	return 0;
}

#ifdef __aarch64__
// The registers that a call may change, but not the one that finds a thread-local.
#define REGISTERS(op) \
	"	" op " x2, x3, [sp, #16]\n" \
	"	" op " x4, x5, [sp, #32]\n" \
	"	" op " x6, x7, [sp, #48]\n" \
	"	" op " x8, x9, [sp, #64]\n" \
	"	" op " x10, x11, [sp, #80]\n" \
	"	" op " x12, x13, [sp, #96]\n" \
	"	" op " x14, x15, [sp, #112]\n" \
	"	" op " q0, q1, [sp, #128]\n" \
	"	" op " q2, q3, [sp, #160]\n" \
	"	" op " q4, q5, [sp, #192]\n" \
	"	" op " q6, q7, [sp, #224]\n" \
	"	" op " q8, q9, [sp, #256]\n" \
	"	" op " q10, q11, [sp, #288]\n" \
	"	" op " q12, q13, [sp, #320]\n" \
	"	" op " q14, q15, [sp, #352]\n" \
	"	" op " q16, q17, [sp, #384]\n" \
	"	" op " q18, q19, [sp, #416]\n" \
	"	" op " q20, q21, [sp, #448]\n" \
	"	" op " q22, q23, [sp, #480]\n" \
	"	" op " q24, q25, [sp, #512]\n" \
	"	" op " q26, q27, [sp, #544]\n" \
	"	" op " q28, q29, [sp, #576]\n" \
	"	" op " q30, q31, [sp, #608]\n"
#endif

#ifdef __linux__
static struct block *get_block(void) {
	uint64_t pid = (uint64_t)getpid(), tid = (uint64_t)syscall(SYS_gettid);
	static uint32_t turn; // so that one thread's claims differ
	uint64_t owner = tid | (uint64_t)__atomic_add_fetch(&turn, 1, __ATOMIC_SEQ_CST) << 32;
	for (struct block *b = __atomic_load_n(&blocks, __ATOMIC_SEQ_CST); b; b = b->next) {
		uint64_t was = __atomic_load_n(&b->owner, __ATOMIC_SEQ_CST);
		// After a fork, the threads of the parent only look dead.
		if (b->pid == pid && ((was & 0xffffffff) == tid || (syscall(SYS_tgkill, pid, was & 0xffffffff, 0) && errno == ESRCH)) &&
		    __atomic_compare_exchange_n(&b->owner, &was, owner, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST))
			return b;
	}
	struct block *b = mmap(0, TLS_HEAD + TLS_SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	if (b == MAP_FAILED) {
		static const char why[] = "hotcraft: no memory for a thread's variables\n";
		if (write(2, why, sizeof why - 1)) {}
		abort();
	}
	b->owner = owner;
	b->pid = pid;
	b->next = __atomic_load_n(&blocks, __ATOMIC_SEQ_CST);
	while (!__atomic_compare_exchange_n(&blocks, &b->next, b, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) {}
	return b;
}

__attribute__((visibility("hidden"), tls_model("initial-exec"))) __thread volatile uint64_t hotcraft_own;

static uint64_t own_block(void) {
	if (!hotcraft_own) {
		sigset_t all, old;
		sigfillset(&all);
		pthread_sigmask(SIG_SETMASK, &all, &old); // a handler may need the block too
		if (!hotcraft_own) {
			int saved = errno;
			uint64_t data = block_data(get_block());
			memcpy((void *)(uintptr_t)data, tls_image, __atomic_load_n(&tls_used, __ATOMIC_SEQ_CST));
			hotcraft_own = data;
			errno = saved;
		}
		pthread_sigmask(SIG_SETMASK, &old, 0);
	}
	return hotcraft_own;
}

#ifdef __x86_64__
// Patched code calls this instead of __tls_get_addr for a new thread-local.
static uint64_t hotcraft_tls(const uint64_t *var) { return own_block() + var[1]; }
#else
extern char hotcraft_tls[];
extern void *__tls_get_addr(const uint64_t *);

__attribute__((visibility("hidden"), used)) uint64_t hotcraft_find(const uint64_t *descriptor) {
	uint64_t at = ~descriptor[1] ? (uint64_t)(uintptr_t)__tls_get_addr(descriptor + 1) : own_block() + descriptor[2];
	return at - (uint64_t)(uintptr_t)__builtin_thread_pointer();
}

// hotcraft_tls is the function in the descriptor of a thread-local, which x0 points to: the
// function, the module and the offset there. Module 0 is for an offset from the thread
// pointer, which the function returns, and -1 for the blocks. Its callers expect all
// registers but x0 and the flags unchanged.
__asm__(".text\n"
	".globl hotcraft_tls\n"
	".hidden hotcraft_tls\n"
	".type hotcraft_tls, %function\n"
	".p2align 4\n"
	"hotcraft_tls:\n"
	"	.cfi_startproc\n"
	"	hint #34\n" // bti c
	"	stp x1, x2, [sp, #-32]!\n"
	"	.cfi_adjust_cfa_offset 32\n"
	"	str x3, [sp, #16]\n"
	"	ldp x1, x2, [x0, #8]\n"
	"	cbz x1, 1f\n"
	"	cmn x1, #1\n"
	"	b.ne 2f\n"
	"	adrp x3, :gottprel:hotcraft_own\n"
	"	ldr x3, [x3, :gottprel_lo12:hotcraft_own]\n"
	"	mrs x1, tpidr_el0\n"
	"	ldr x3, [x1, x3]\n"
	"	cbz x3, 2f\n"
	"	sub x3, x3, x1\n"
	"	add x2, x3, x2\n"
	"1:	mov x0, x2\n"
	"	ldr x3, [sp, #16]\n"
	"	ldp x1, x2, [sp], #32\n"
	"	.cfi_remember_state\n"
	"	.cfi_adjust_cfa_offset -32\n"
	"	ret\n"
	"	.cfi_restore_state\n"
	"2:	ldr x3, [sp, #16]\n"
	"	ldp x1, x2, [sp], #32\n"
	"	.cfi_adjust_cfa_offset -32\n"
	"	stp x29, x30, [sp, #-16]!\n"
	"	.cfi_def_cfa_offset 16\n"
	"	.cfi_offset 29, -16\n"
	"	.cfi_offset 30, -8\n"
	"	mov x29, sp\n"
	"	.cfi_def_cfa_register 29\n"
	"	sub sp, sp, #656\n"
	"	stp x1, x16, [sp]\n"
	REGISTERS("stp")
	"	str x17, [sp, #640]\n"
	"	str x18, [sp, #648]\n"
	"	bl hotcraft_find\n"
	"	ldr x18, [sp, #648]\n"
	"	ldr x17, [sp, #640]\n"
	REGISTERS("ldp")
	"	ldp x1, x16, [sp]\n"
	"	mov sp, x29\n"
	"	ldp x29, x30, [sp], #16\n"
	"	.cfi_def_cfa 31, 0\n"
	"	.cfi_restore 29\n"
	"	.cfi_restore 30\n"
	"	ret\n"
	"	.cfi_endproc\n"
	".size hotcraft_tls, . - hotcraft_tls\n");
#endif

static uint64_t thread_local_function(void) { return (uint64_t)(uintptr_t)hotcraft_tls; }
#endif

#ifdef __APPLE__
extern char hotcraft_tls[];
static pthread_key_t tls_key;
__attribute__((visibility("hidden"))) uint64_t hotcraft_tls_slot;

// hotcraft_tls takes the place of dyld's function in the descriptor of a
// thread-local, which x0 points to. Its callers expect all registers but x0,
// x16 and x17 unchanged.
__asm__(".text\n"
	".globl _hotcraft_tls\n"
	".p2align 2\n"
	"_hotcraft_tls:\n"
	"	adrp x16, _hotcraft_tls_slot@PAGE\n"
	"	ldr x16, [x16, _hotcraft_tls_slot@PAGEOFF]\n"
	"	mrs x17, TPIDRRO_EL0\n"
	"	and x17, x17, #-8\n"
	"	ldr x17, [x17, x16, lsl #3]\n"
	"	cbz x17, 2f\n"
	"1:	ldr x16, [x0, #16]\n"
	"	add x0, x17, x16\n"
	"	ret\n"
	"2:	stp x29, x30, [sp, #-16]!\n"
	"	mov x29, sp\n"
	"	sub sp, sp, #656\n"
	"	stp x0, x1, [sp, #0]\n"
	REGISTERS("stp")
	"	mrs x16, NZCV\n"
	"	str x16, [sp, #640]\n"
	"	bl _hotcraft_new_block\n"
	"	mov x17, x0\n"
	"	ldr x16, [sp, #640]\n"
	"	msr NZCV, x16\n"
	REGISTERS("ldp")
	"	ldp x0, x1, [sp, #0]\n"
	"	mov sp, x29\n"
	"	ldp x29, x30, [sp], #16\n"
	"	b 1b\n");

// A thread's block is free once its other destructors ran: they may use it.
static void leave_block(void *data) {
	struct block *b = (struct block *)((char *)data - TLS_HEAD);
	if (++b->rounds < PTHREAD_DESTRUCTOR_ITERATIONS) pthread_setspecific(tls_key, data);
	else __atomic_store_n(&b->owner, 0, __ATOMIC_SEQ_CST);
}

__attribute__((visibility("hidden"), used)) uint64_t hotcraft_new_block(void) {
	sigset_t all, old;
	sigfillset(&all);
	pthread_sigmask(SIG_SETMASK, &all, &old); // a handler may need the block too
	void *had = pthread_getspecific(tls_key);
	if (had) {
		pthread_sigmask(SIG_SETMASK, &old, 0);
		return (uint64_t)had;
	}
	int saved = errno;
	struct block *b = __atomic_load_n(&blocks, __ATOMIC_SEQ_CST);
	for (uint64_t none = 0; b && !__atomic_compare_exchange_n(&b->owner, &none, 1, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); none = 0) b = b->next;
	if (!b) {
		b = mmap(0, TLS_HEAD + TLS_SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		if (b == MAP_FAILED) abort();
		b->owner = 1;
		b->next = __atomic_load_n(&blocks, __ATOMIC_SEQ_CST);
		while (!__atomic_compare_exchange_n(&blocks, &b->next, b, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) {}
	}
	b->rounds = 0;
	memcpy((void *)block_data(b), tls_image, __atomic_load_n(&tls_used, __ATOMIC_SEQ_CST));
	pthread_setspecific(tls_key, (void *)block_data(b));
	errno = saved;
	pthread_sigmask(SIG_SETMASK, &old, 0);
	return block_data(b);
}

static uint64_t thread_local_function(void) {
	if (!hotcraft_tls_slot && !pthread_key_create(&tls_key, leave_block)) hotcraft_tls_slot = tls_key;
	return hotcraft_tls_slot ? (uint64_t)(uintptr_t)hotcraft_tls : 0;
}
#endif

// ---------------------------------------------------------------- common

static int joined = 1; // it was running before, so its calls of dlopen and dlclose don't come here

static pthread_mutex_t images_lock = PTHREAD_RECURSIVE_MUTEX_INITIALIZER; // a signal handler may fork
static struct image *images, *before; // now, and the last time
static size_t nimages, nbefore, room;
static uint64_t last_id, first_ids; // up to first_ids, an image is never unloaded
static uint32_t loading, closing, closed; // calls of dlopen under way, and of dlclose begun and ended
static uint32_t opening, since;		  // calls of dlopen before their refresh, and closed when the first began
static uint32_t lost, listed;		  // how often libraries were gone, and that when hotcraft last got the list
static pthread_mutex_t closing_lock = PTHREAD_MUTEX_INITIALIZER; // held while hotcraft writes into a library

// settled means that no library is about to go, or may be where another was.
static int settled(void) {
	uint32_t now = __atomic_load_n(&closed, __ATOMIC_SEQ_CST);
	return __atomic_load_n(&closing, __ATOMIC_SEQ_CST) == now && (!__atomic_load_n(&opening, __ATOMIC_SEQ_CST) || __atomic_load_n(&since, __ATOMIC_SEQ_CST) == now);
}

static int as_listed(void) { return settled() && __atomic_load_n(&lost, __ATOMIC_SEQ_CST) == listed; }

static int renew; // for note_image

static void note_image(const struct image *im, const char *name) {
	if (nimages == room) {
		void *p = realloc(images, (room + 64) * sizeof *images);
		if (!p) return;
		images = p;
		room += 64;
	}
	struct image *to = &images[nimages];
	*to = *im;
	char *path = joined || renew ? realpath(name, 0) : 0;
	int doubt = 0;
	for (size_t i = 0; i < nbefore; i++) {
		struct image *was = &before[i];
		if (!was->id || was->lo != im->lo || was->hi != im->hi) continue;
		if (path && was->name && (joined || was->id > first_ids) && strcmp(path, was->name)) {
			doubt = !joined; // another library, or its link leads to another file now
			continue;
		}
		free(path);
		*to = *was;
		was->id = 0;
		nimages++;
		return;
	}
	if (!path) path = realpath(name, 0);
	struct stat st;
	if (path && !doubt && !stat(path, &st)) {
		to->inode = (uint64_t)st.st_ino;
		to->size = (uint64_t)st.st_size;
#ifdef __APPLE__
		to->changed = (uint64_t)st.st_mtimespec.tv_sec * 1000000000u + (uint64_t)st.st_mtimespec.tv_nsec;
#else
		to->changed = (uint64_t)st.st_mtim.tv_sec * 1000000000u + (uint64_t)st.st_mtim.tv_nsec;
#endif
	}
	to->name = path;
	to->name_len = path ? strlen(path) : 0;
	nimages++;
}

static int missed; // refresh failed after the program had loaded or closed one

// refresh keeps the list if there is no memory for a new one.
// again: a library may have been closed and another loaded to the same place.
static int refresh(int again) {
	static uint64_t whole; // moves() when the list was made, or 0 if some weren't ready
	pthread_mutex_lock(&images_lock);
	uint64_t now = moves();
	if (!again && nimages && now == whole) { // the C library reserves 64 MB for a thread that calls malloc
		pthread_mutex_unlock(&images_lock);
		return 0;
	}
	size_t most = nimages + 64;
	struct image *list = malloc(most * sizeof *list);
	if (!list) {
		pthread_mutex_unlock(&images_lock);
		return -1;
	}
	again |= __atomic_exchange_n(&missed, 0, __ATOMIC_SEQ_CST);
	before = images, nbefore = nimages;
	images = list, nimages = 0, room = most;
	int gone = renew = again, busy = __atomic_load_n(&loading, __ATOMIC_SEQ_CST) != 0; // new ones may not be ready
	each_loaded(note_image);
	for (size_t i = 0; i < nbefore; i++) {
		if (!before[i].id) continue;
		free(before[i].name);
		gone = 1;
	}
	if (gone) __atomic_add_fetch(&lost, 1, __ATOMIC_SEQ_CST);
	free(before);
	before = 0, nbefore = 0;
	size_t kept = 0;
	for (size_t i = 0; i < nimages; i++) {
		if (busy && !images[i].id) {
			free(images[i].name);
			continue;
		}
		if (!images[i].id || (again && images[i].id > first_ids)) images[i].id = ++last_id;
		images[kept++] = images[i];
	}
	whole = kept == nimages ? now : 0;
	nimages = kept;
	if (!first_ids) first_ids = last_id;
	pthread_mutex_unlock(&images_lock);
	return 0;
}

static int update(int again) {
	int failed = refresh(again);
	if (!failed) return 0;
	__atomic_store_n(&missed, 1, __ATOMIC_SEQ_CST);
	__atomic_add_fetch(&lost, 1, __ATOMIC_SEQ_CST);
	return failed;
}

static uint32_t holding, asked, answered;
static pthread_mutex_t waiting_lock = PTHREAD_MUTEX_INITIALIZER;
static uint32_t waiting; // threads in wait_patched
static uint64_t claimed; // when hotcraft last asked for that
static pid_t served; // this process, once connected; a fork that isn't goes its own way
static __thread int depth;

static int waits(uint64_t since, int done) {
	pthread_mutex_lock(&waiting_lock);
	int yes = !done && now_ns() - (claimed > since ? claimed : since) < 5000000000u;
	if (!yes) waiting--;
	pthread_mutex_unlock(&waiting_lock);
	return yes;
}

// wait_patched waits until hotcraft has patched what was just loaded.
static void wait_patched(void) {
	if (!__atomic_load_n(&holding, __ATOMIC_SEQ_CST)) return;
	uint32_t mine = __atomic_add_fetch(&asked, 1, __ATOMIC_SEQ_CST);
	uint64_t since = now_ns();
	pthread_mutex_lock(&waiting_lock);
	waiting++;
	pthread_mutex_unlock(&waiting_lock);
	int done = 0;
	call_agent();
	while (waits(since, done)) {
		usleep(200);
		done = (int32_t)(__atomic_load_n(&answered, __ATOMIC_SEQ_CST) - mine) >= 0 || !__atomic_load_n(&holding, __ATOMIC_SEQ_CST);
	}
}

static void *load(const char *file, int mode, void *caller);
static int unload(void *handle);
static void *keep(uint64_t at); // takes a reference to the library there; its file may have been replaced

static void *open_library(const char *file, int mode, void *caller) {
	if (served != getpid()) return load(file, mode, caller);
	uint32_t were = __atomic_load_n(&closed, __ATOMIC_SEQ_CST);
	if (!__atomic_fetch_add(&opening, 1, __ATOMIC_SEQ_CST)) __atomic_store_n(&since, were, __ATOMIC_SEQ_CST);
	__atomic_add_fetch(&loading, 1, __ATOMIC_SEQ_CST);
	depth++;
	void *h = load(file, mode, caller);
	depth--;
	__atomic_sub_fetch(&loading, 1, __ATOMIC_SEQ_CST);
	int saved = errno, again = __atomic_load_n(&closing, __ATOMIC_SEQ_CST) != were;
	uint64_t newest = __atomic_load_n(&last_id, __ATOMIC_SEQ_CST);
	// A library's constructor calls this with the loader locked.
	int look = file && !depth && (h || again);
	int failed = look && update(again);
	__atomic_sub_fetch(&opening, 1, __ATOMIC_SEQ_CST);
	if (failed || (look && __atomic_load_n(&last_id, __ATOMIC_SEQ_CST) != newest)) wait_patched();
	errno = saved;
	return h;
}

static int close_library(void *handle) {
	if (served != getpid()) return unload(handle);
	pthread_mutex_lock(&closing_lock);
	__atomic_add_fetch(&closing, 1, __ATOMIC_SEQ_CST);
	pthread_mutex_unlock(&closing_lock);
	depth++;
	int rc = unload(handle), saved = errno;
	depth--;
	update(0);
	__atomic_add_fetch(&closed, 1, __ATOMIC_SEQ_CST);
	errno = saved;
	return rc;
}

#ifdef __APPLE__
// dlopen takes the image that asks from its return address. If another
// library that is preloaded has its own, it is that one here.
static void *load(const char *file, int mode, void *caller) {
	static void *(*from)(const char *, int, void *);
	static int ready;
	if (!__atomic_load_n(&ready, __ATOMIC_ACQUIRE)) {
		Dl_info a, b;
		void *f = dlsym(RTLD_DEFAULT, "dlopen_from");
		if (f && dladdr(f, &a) && dladdr((void *)dlopen, &b) && a.dli_fbase == b.dli_fbase) from = (void *(*)(const char *, int, void *))f;
		__atomic_store_n(&ready, 1, __ATOMIC_RELEASE);
	}
	return from ? from(file, mode, caller) : dlopen(file, mode);
}

static int unload(void *handle) { return dlclose(handle); }

static void *keep(uint64_t at) {
	Dl_info info;
	return dladdr((void *)at, &info) && info.dli_fname ? dlopen(info.dli_fname, RTLD_LAZY | RTLD_NOLOAD) : 0;
}

static void *our_dlopen(const char *file, int mode) { return open_library(file, mode, __builtin_return_address(0)); }

__attribute__((used, section("__DATA,__interpose"))) static const struct {
	const void *ours, *theirs;
} interpose[] = {{(const void *)our_dlopen, (const void *)dlopen}, {(const void *)close_library, (const void *)dlclose}};
#else
// folders lists where the loader looks for what an image loads.
static Dl_serinfo *folders(struct link_map *map) {
	Dl_serinfo size, *all;
	if (dlinfo(map, RTLD_DI_SERINFOSIZE, &size) || !(all = malloc(size.dls_size))) return 0;
	if (!dlinfo(map, RTLD_DI_SERINFOSIZE, all) && !dlinfo(map, RTLD_DI_SERINFO, all)) return all;
	free(all);
	return 0;
}

// The loader would look in the agent's folders, not in those of the image that asks.
static int find_near(const char *file, void *caller, char *out, size_t n) {
	Dl_info info;
	struct link_map *map = 0;
	if (!dladdr1(caller, &info, (void **)&map, RTLD_DL_LINKMAP) || !map) return 0;
	if (!strncmp(file, "$ORIGIN", 7) || !strncmp(file, "${ORIGIN}", 9)) {
		char origin[PATH_MAX];
		if (dlinfo(map, RTLD_DI_ORIGIN, origin)) return 0;
		return snprintf(out, n, "%s%s", origin, file + (file[1] == '{' ? 9 : 7)) < (int)n;
	}
	struct link_map *us = 0;
	if (strchr(file, '/') || !dladdr1(&link_to, &info, (void **)&us, RTLD_DL_LINKMAP) || !us) return 0;
	Dl_serinfo *theirs = folders(map), *ours = folders(us);
	unsigned most = theirs ? theirs->dls_cnt : 0;
	// The last ones are the same. The loader looks there itself, and in its cache first.
	for (unsigned k = ours ? ours->dls_cnt : 0; most && k && !strcmp(theirs->dls_serpath[most - 1].dls_name, ours->dls_serpath[k - 1].dls_name); k--) most--;
	int found = 0;
	for (unsigned i = 0; i < most && !found; i++) {
		ElfW(Ehdr) head;
		int fd = snprintf(out, n, "%s/%s", theirs->dls_serpath[i].dls_name, file) < (int)n ? open(out, O_RDONLY | O_CLOEXEC) : -1;
		found = fd >= 0 && read(fd, &head, sizeof head) == sizeof head && !memcmp(head.e_ident, ELFMAG "\2", 5) &&
			head.e_machine == (JUMP_SIZE == 4 ? EM_AARCH64 : EM_X86_64);
		if (fd >= 0) close(fd);
	}
	free(theirs);
	free(ours);
	return found;
}

static void *real(const char *name) {
	void *f = dlsym(RTLD_NEXT, name);
	if (!f) abort();
	return f;
}

static void *load(const char *file, int mode, void *caller) {
	static void *(*next)(const char *, int);
	if (!next) next = (void *(*)(const char *, int))real("dlopen");
	char path[PATH_MAX];
	if (file && *file) {
		void *h = strchr(file, '/') || strchr(file, '$') ? 0 : next(file, mode | RTLD_NOLOAD);
		if (h) return h;
		if (find_near(file, caller, path, sizeof path)) file = path;
	}
	return next(file, mode);
}

static int unload(void *handle) {
	static int (*next)(void *);
	if (!next) next = (int (*)(void *))real("dlclose");
	return next(handle);
}

static void *keep(uint64_t at) {
	Dl_info info;
	struct link_map *map = 0;
	return dladdr1((void *)at, &info, (void **)&map, RTLD_DL_LINKMAP) && map ? load(map->l_name, RTLD_LAZY | RTLD_NOLOAD, 0) : 0;
}

__attribute__((visibility("default"))) void *dlopen(const char *file, int mode) {
	return open_library(file, mode, __builtin_return_address(0));
}

__attribute__((visibility("default"))) int dlclose(void *handle) { return close_library(handle); }

struct listing {
	each *f;
	void *data;
	struct mapped *first;
	int told;
};

// with_files adds the files behind the program. Unwinders rely on the loader's
// lock, which is held here, and on dlpi_adds to change with the list.
static int with_files(struct dl_phdr_info *info, size_t size, void *data) {
	struct listing *l = data;
	info->dlpi_adds += l->first->n;
	struct dl_phdr_info own = {.dlpi_phnum = 1, .dlpi_adds = info->dlpi_adds, .dlpi_subs = info->dlpi_subs};
	int rc = l->f(info, size, l->data);
	if (l->told) return rc;
	l->told = 1;
	for (struct mapped *m = l->first; m && !rc; m = m->next) {
		own.dlpi_addr = m->base, own.dlpi_name = m->path, own.dlpi_phdr = &m->code;
		rc = l->f(&own, sizeof own, l->data);
	}
	return rc;
}

// Only a program with a sanitizer has files in the list. They stay there: a
// patch never takes the place of another.
__attribute__((visibility("default"))) int dl_iterate_phdr(each *f, void *data) {
	struct listing l = {f, data, __atomic_load_n(&mapped, __ATOMIC_ACQUIRE), 0};
	return l.first ? iterate(with_files, &l) : iterate(f, data);
}
#endif

// What a fork has to know about its parent. The lock keeps the program from
// forking in the middle of a change.
static pthread_mutex_t changing = PTHREAD_RECURSIVE_MUTEX_INITIALIZER;
static uint64_t changes; // requests that changed the program

// changed counts one that was made with the lock held.
static int changed(int rc) {
	if (!rc) changes++;
	pthread_mutex_unlock(&changing);
	return rc;
}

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

// original adds code to put back: an address, and up to 7 bytes with their number in the 8th.
static int original(const struct redirect *r, size_t n) {
	if (n > sizeof plan / sizeof *plan - nplan) return FAIL("too many functions in one save");
	for (size_t i = 0; i < n; i++, nplan++) {
		plan[nplan] = r[i];
		memcpy(jumps[nplan], &r[i].to, 8);
	}
	return 0;
}

static volatile uint64_t applied; // how often

// What stays when hotcraft ends: a note for one that comes later and reads it
// from outside, and hooks that still have to run.
#define NOTE "hotcraft was here:"
__attribute__((visibility("default"))) char hotcraft_note[4096] = NOTE;
static struct mark {
	uint64_t pending; // it counts from the next jump on
	uint64_t n;
	struct {
		uint64_t hook, arg, in;
	} later[1024];
	char note[4096 - 64];
} left, next;

static void leave(const struct mark *m) {
	left = *m;
	memcpy(hotcraft_note + sizeof NOTE - 1, left.note, sizeof left.note);
}

// apply writes the jumps. Every other thread is stopped, so neither this nor
// requests() may take a lock then: no malloc, no stdio, no strerror, nothing of
// the loader.
static int apply(void) {
	if (!as_listed()) return fail_still("a library was closed", 0);
	for (size_t i = 0; i < nexpected; i++)
		if (memcmp((void *)expected[i].at, &expected[i].to, expected[i].to >> 56)) return fail_still("the code changed meanwhile", 0);
	static struct mark before;
	int marks = nplan && next.pending;
	if (marks) before = left, leave(&next), next.pending = 0;
	int rc = write_plan();
	if (rc && marks) leave(&before);
	if (!rc && nplan) changes++;
	applied++;
	return rc;
}

#ifdef __linux__
// allowed asks hotcraft whether to go on, now that the threads stand still.
static int allowed(int fd) {
	uint32_t head[2];
	return reply(fd, 0, 0, 0) || read_full(fd, head, sizeof head) ? -1 : head[0] == OP_APPLY;
}
#else
static int allowed(int fd) {
	(void)fd;
	return 1;
}
#endif

// commit redirects all functions in one stop, so no thread sees half a save.
static int commit(int fd, uint64_t *ns) {
	int busy = 0, unseen = 0;
	uint64_t stuck_since = 0, start = now_ns();
	useconds_t t = 1000;
	for (uint64_t give_up = start + 5000000000u; now_ns() < give_up; usleep(t), t = longer(t)) {
		uint64_t t0 = now_ns();
		int rc = 0;
		long used = -1;
		busy = stop_threads(plan, nplan);
		if (!busy && (used = in_use()) >= 0) busy = 1;
		if (!busy && (rc = allowed(fd)) > 0) rc = apply();
		resume_threads();
		if (used >= 0 && t0 - start > 1000000000u) return FAIL("in use: %ld", used);
		*ns = now_ns() - stopped_since;
		if (!busy) return rc;
		if (busy == UNSEEN) unseen = 1;
		if (busy == CROWDED || busy == FILTERED) break;
		// Signals are also blocked for a moment while a thread leaves a signal
		// handler or starts another thread. Only one that keeps it up can't be stopped.
		if (busy != DEAF && busy != SMALL) stuck_since = 0;
		else if (!stuck_since) stuck_since = t0;
		else if (t0 - stuck_since > 1000000000u) break;
	}
	return say(busy == HERE && unseen ? UNSEEN : busy); // the one that lasts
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
	pthread_t runner;
	void (*hook)(const void *);
	const void *arg;
} safe = {.lock = PTHREAD_MUTEX_INITIALIZER, .wake = PTHREAD_COND_INITIALIZER};

// run_hooks runs what OP_CALL asks for, with the lock held in between.
static void run_hooks(int held) {
	while (held ? safe.want : safe.own) {
		if (safe.state != ASKED || held != safe.held) {
			pthread_cond_wait(&safe.wake, &safe.lock);
			continue;
		}
		safe.runner = pthread_self();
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
	// To the thread sanitizer, a global that is set up here never reaches the other threads.
	void *f = dlsym(RTLD_DEFAULT, "__tsan_ignore_thread_begin");
	if (f) ((void (*)(void))f)();
	pthread_mutex_lock(&safe.lock);
	run_hooks(0);
	pthread_mutex_unlock(&safe.lock);
	if (f && (f = dlsym(RTLD_DEFAULT, "__tsan_ignore_thread_end"))) ((void (*)(void))f)();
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
	for (size_t i = 0; i < left.n; i++)
		if (left.later[i].hook == hook) left.later[i].hook = 0;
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

// call_in does the same for a hook of the library that is at in, unless that is 0.
static int call_in(uint64_t in, uint64_t hook, uint64_t arg, uint64_t ms) {
	void *lib = in ? keep(in) : 0;
	if (in && (!lib || !as_listed())) {
		if (lib) unload(lib);
		return FAIL("a library was closed");
	}
	int rc = call(hook, arg, ms);
	if (lib && rc == 1) unload(lib); // it stays loaded if the hook is still running
	return rc;
}

static void release(void) {
	pthread_mutex_lock(&safe.lock);
	__atomic_store_n(&safe.want, 0, __ATOMIC_RELEASE);
	pthread_cond_broadcast(&safe.wake);
	pthread_mutex_unlock(&safe.lock);
}

// finish does what hotcraft would have done if it hadn't ended.
static void finish(void) {
	const uint64_t long_enough = 1u << 30;
	hold(0, long_enough); // one may still be running
	for (size_t i = 0; i < left.n; i++)
		if (left.later[i].hook) call_in(left.later[i].in, left.later[i].hook, left.later[i].arg, long_enough);
	pthread_mutex_lock(&safe.lock);
	safe.own = 0;
	pthread_mutex_unlock(&safe.lock);
	release();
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
		(void)no_memory();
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

// begin makes the last changes to a program that hasn't begun: a list of
// address, length, protection and bytes, and the redirects.
static int begin(const unsigned char *p, size_t n) {
	uint64_t w[3];
	for (size_t at = 0; at < n; at += w[1]) {
		if (n - at < sizeof w) return FAIL("a write is cut short");
		memcpy(w, p + at, sizeof w);
		at += sizeof w;
		if (n - at < w[1]) return FAIL("a write is cut short");
		if (write_data(w[0], p + at, w[1], (int)w[2], page_size)) return -1;
	}
	listed = __atomic_load_n(&lost, __ATOMIC_SEQ_CST); // this is about the program itself, which nothing closes
	if (next.pending) leave(&next), next.pending = 0;
	int rc = apply();
	changes = 0; // nothing has forked yet
	return rc;
}

struct piece {
	uint64_t from, to;
};

static struct {
	uint64_t at, value;
} found[4096];

#ifdef __APPLE__
// What looks like a pointer in the system's libraries and in malloc's own data before
// any code of the program has run, such as two small numbers next to each other. As
// long as it stays the same, the program didn't store it.
static struct {
	uint64_t at, value;
} earlier[4096];
static size_t nearlier;

static void remember(void) {
	static uint64_t copy[2048];
	free(realpath("/", 0)); // this keeps the number of the disk, followed by a 1
	for (uint64_t from = 0, to = 0; memory_next(&from, &to);)
		for (uint64_t at = from, got; neat && at < to; at += got) {
			got = memory_copy(at, copy, to - at < sizeof copy ? to - at : sizeof copy);
			for (size_t i = 0; i < got / 8; i++) {
				uint64_t v = copy[i] & ~0ull >> 16;
				if (v < 1ull << 32 || v >= SHARED_REGION_BASE_ARM64) continue;
				if (nearlier == sizeof earlier / sizeof *earlier) return;
				earlier[nearlier].at = at + i * 8;
				earlier[nearlier++].value = v;
			}
			if (!got) got = page_size;
		}
}

static int was_there(uint64_t at, uint64_t value) {
	size_t from = 0, to = nearlier;
	while (from < to) {
		size_t mid = (from + to) / 2;
		if (earlier[mid].at < at) from = mid + 1;
		else to = mid;
	}
	return from < nearlier && earlier[from].at == at && earlier[from].value == value;
}
#else
static void remember(void) {}
static int was_there(uint64_t at, uint64_t value) { return (void)at, (void)value, 0; }
#endif

// pointers finds what in writable memory looks like a pointer into one of the
// pieces from outside of them, at any address, as a packed struct can have one.
// The upper 16 bits may be a tag. It returns how many it found, and stops when
// found is full.
static ssize_t pointers(const struct piece *in, size_t nin) {
	static unsigned char copy[1 << 20];
	uint64_t mine[][2] = {
	    {(uintptr_t)in, (uintptr_t)(in + nin)},
	    {(uintptr_t)copy, (uintptr_t)(copy + sizeof copy)},
	    {(uintptr_t)found, (uintptr_t)found + sizeof found},
	    {(uintptr_t)&in - 65536, (uintptr_t)&in + 65536}, // this thread's stack
	    {(uintptr_t)plan, (uintptr_t)plan + sizeof plan},
	    {(uintptr_t)expected, (uintptr_t)expected + sizeof expected},
#ifdef __APPLE__
	    {(uintptr_t)avoid, (uintptr_t)avoid + sizeof avoid},
	    {(uintptr_t)frames, (uintptr_t)frames + sizeof frames},
	    {(uintptr_t)part, (uintptr_t)part + sizeof part},
	    {(uintptr_t)unwinds, (uintptr_t)unwinds + sizeof unwinds},
	    {(uintptr_t)answers, (uintptr_t)answers + sizeof answers},
	    {(uintptr_t)earlier, (uintptr_t)earlier + sizeof earlier},
#else
	    {(uintptr_t)exposed, (uintptr_t)exposed + sizeof exposed},
	    {(uintptr_t)pages, (uintptr_t)pages + sizeof pages},
#endif
	};
	size_t n = 0;
	uint64_t low = ~0ull, high = 0;
	for (size_t j = 0; j < nin; j++) {
		if (in[j].from < low) low = in[j].from;
		if (in[j].to > high) high = in[j].to;
	}
	if (memory_open()) return -1;
	for (uint64_t from = 0, to = 0, last = 0; memory_next(&from, &to); last = to)
		for (uint64_t at = from == last ? from - 7 : from, got; at < to; at += got) { // one may begin before this piece
			got = memory_copy(at, copy, to - at < sizeof copy ? to - at : sizeof copy);
			for (uint64_t i = 0; i + 8 <= got; i++) {
				uint64_t v;
				memcpy(&v, copy + i, 8);
				if (!untagged) v &= ~0ull >> 16;
				if (v - low >= high - low || (neat && (at + i) % 8)) continue;
				for (size_t j = 0; j < nin; j++) {
					if (v - in[j].from >= in[j].to - in[j].from) continue;
					int own = crash_owns(at + i) || was_there(at + i, v);
					for (size_t k = 0; k < sizeof mine / sizeof *mine; k++) own |= at + i >= mine[k][0] && at + i < mine[k][1];
					for (size_t k = 0; k < nin; k++) own |= at + i >= in[k].from && at + i < in[k].to;
					if (own) continue;
					found[n].at = at + i;
					found[n].value = v;
					if (++n == sizeof found / sizeof *found) return memory_close(), (ssize_t)n;
				}
			}
			if (got < 8) got = page_size - at % page_size;
			else if (at + got < to) got -= 7; // one may begin at the end of this copy
		}
	memory_close();
	return (ssize_t)n;
}

// list_images waits for a dlclose under way, whose images are still there.
static int list_images(int fd) {
	for (int i = 0; !settled() && i < 1000; i++) usleep(1000);
	pthread_mutex_lock(&images_lock);
	int failed = refresh(0);
	if (!failed) listed = __atomic_load_n(&lost, __ATOMIC_SEQ_CST);
	size_t n = 0;
	for (size_t i = 0; i < nimages; i++) n += offsetof(struct image, name) + images[i].name_len;
	char *out = failed ? MAP_FAILED : mmap(0, n + 1, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0), *at = out;
	for (size_t i = 0; out != MAP_FAILED && i < nimages; i++) {
		memcpy(at, &images[i], offsetof(struct image, name));
		at += offsetof(struct image, name);
		if (images[i].name) memcpy(at, images[i].name, images[i].name_len);
		at += images[i].name_len;
	}
	pthread_mutex_unlock(&images_lock);
	if (out == MAP_FAILED) return reply(fd, no_memory(), 0, 0);
	int rc = reply(fd, 0, out, (uint32_t)n);
	munmap(out, n + 1);
	return rc;
}

// To ThreadSanitizer, memcpy would be a write by the program.
static void put(void *to, const void *from, size_t n) {
	unsigned char *t = to;
	const unsigned char *f = from;
	for (size_t w; n; t += w, f += w, n -= w) { // a thread that reads a number gets a whole one
		for (w = 8; w > n || (uintptr_t)t % w;) w /= 2;
		uint64_t v = 0;
		memcpy(&v, f, w);
		if (w == 8) *(volatile uint64_t *)t = v;
		else if (w == 4) *(volatile uint32_t *)t = (uint32_t)v;
		else if (w == 2) *(volatile uint16_t *)t = (uint16_t)v;
		else *(volatile unsigned char *)t = (unsigned char)v;
	}
}

// The next hcc that attaches reads this from outside, and uses this copy of the
// agent again if it is 1.
__attribute__((visibility("default"))) uint32_t hotcraft_idle;
static int used; // something may refer to memory for new code, for as long as the program runs

// uses reports whether that is so after a request.
static int uses(uint32_t op, const unsigned char *p, uint32_t n) {
	uint64_t v[3] = {0};
	memcpy(v, p, n < sizeof v ? n : sizeof v);
	switch (op) {
	case OP_WRITE:
		return v[1] == 2 ? n != sizeof v || v[2] != self.at_frame : v[0] - self.pool >= self.pool_size;
	case OP_COMMIT: case OP_APPLY:
		return nplan > 0;
	case OP_MARK:
		return v[1] > 0;
	case OP_DLSYM: case OP_DLSYM_IN: case OP_PREPARE: case OP_ORIGINAL: case OP_EXPECT: case OP_AVOID:
	case OP_THREAD: case OP_THREADS: case OP_STACKS: case OP_THAW: case OP_HOLD: case OP_RELEASE: case OP_READ:
	case OP_IMAGES: case OP_KEEP: case OP_HOLD_LOADS: case OP_CLAIM: case OP_GO: case OP_POINTERS: case OP_RESUME:
	case OP_SETTLE: case OP_CRASHED: case OP_SPARE: case OP_STILL: case OP_BEGUN:
		return 0;
	}
	return 1;
}

static void one_by_one(void (*add)(const void *), uint64_t at, uint64_t n) {
	for (uint64_t end = at + n; at < end;) {
		uint32_t len, id;
		memcpy(&len, (void *)at, 4);
		if (!len) break;
		memcpy(&id, (void *)(at + 4), 4);
		if (id) add((void *)at);
		at += 4 + len;
	}
}

#ifndef __APPLE__
struct unwinder {
	uint64_t image, add, search, single; // search may be 0
};

static int is_loaded(uint64_t id) {
	int yes = 0;
	pthread_mutex_lock(&images_lock);
	for (size_t i = 0; i < nimages; i++) yes |= images[i].id == id;
	pthread_mutex_unlock(&images_lock);
	return yes;
}

// teach tells unwinders about new code, but not those that are gone.
static int teach(uint64_t at, uint64_t len, uint64_t pc, const unsigned char *list, size_t n) {
	int rc = 0;
	pthread_mutex_lock(&closing_lock);
	if (!settled()) rc = FAIL("a library was closed");
	for (size_t i = 0; !rc && i < n; i++) {
		struct unwinder u;
		void *bases[3];
		memcpy(&u, list + i * sizeof u, sizeof u);
		if (!is_loaded(u.image)) continue;
		void (*add)(const void *) = (void (*)(const void *))u.add;
		if (u.single)
			one_by_one(add, at, len);
		else
			add((void *)at);
		// The first search allocates memory. A crash may be in malloc.
		if (u.search) ((const void *(*)(void *, void *))u.search)((void *)pc, bases);
	}
	pthread_mutex_unlock(&closing_lock);
	return rc;
}
#endif

// read_memory fails if a part isn't there.
static int read_memory(uint64_t at, unsigned char *to, uint64_t n) {
#ifdef __APPLE__
	return memory_copy(at, to, n) != n;
#else
	struct iovec here = {to, n}, there = {(void *)(uintptr_t)at, n};
	if (syscall(SYS_process_vm_readv, (pid_t)syscall(SYS_gettid), &here, 1, &there, 1, 0) == (ssize_t)n) return 0;
	uint64_t done = 0;
	int file = open("/proc/thread-self/mem", O_RDONLY | O_CLOEXEC); // also has what the program itself may not read
	for (ssize_t got; done < n && (got = pread(file, to + done, n - done, (off_t)(at + done))) > 0;) done += (uint64_t)got;
	if (file >= 0) close(file);
	return done != n;
#endif
}

static int send_memory(int fd, uint64_t at, uint64_t n) {
	unsigned char few[4096], *to = few;
	if (n > sizeof few) to = mmap(0, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (to == MAP_FAILED) return reply(fd, no_memory(), 0, 0);
	int failed = read_memory(at, to, n);
	if (failed) failed = as_listed() ? FAIL("the program's memory at %#llx can't be read", (unsigned long long)at) : FAIL("a library was closed");
	int rc = reply(fd, failed, to, (uint32_t)n);
	if (to != few) munmap(to, n);
	return rc;
}

static uint32_t begun; // 1 once hotcraft has asked all that it needs at the start, 2 if the agent only waits then

static int handle(int fd, uint32_t op, unsigned char *p, uint32_t n) {
	uint64_t a = 0, b = 0;
	if (n >= 8) memcpy(&a, p, 8);
	if (n >= 16) memcpy(&b, p + 8, 8);
	switch (op) {
	case OP_DLSYM: {
		uint64_t v = (uint64_t)(uintptr_t)dlsym(RTLD_DEFAULT, (char *)p); // NUL-terminated by serve
		if (!strcmp((char *)p, "hotcraft_tls")) v = thread_local_function();
		return reply(fd, 0, &v, 8);
	}
	case OP_WRITE: { // address, 1 = code or 2 = in a library, bytes
		if (b == 2) {
			pthread_mutex_lock(&closing_lock);
			int same = as_listed();
			if (same) put((void *)a, p + 16, n - 16);
			pthread_mutex_unlock(&closing_lock);
			return reply(fd, same ? 0 : FAIL("a library was closed"), 0, 0);
		}
		pthread_mutex_lock(&changing);
		int rc = fill_pool(a, n - 16);
		if (!rc) put((void *)a, p + 16, n - 16);
		if (!rc && b) rc = make_exec(a, (n - 16 + page_size - 1) & ~(page_size - 1));
		return reply(fd, changed(rc), 0, 0);
	}
	case OP_FILE: { // address, length, offset in the file, its path
#ifdef __linux__
		uint64_t off;
		memcpy(&off, p + 16, 8);
		int rc = fill_pool(a, b) ? -1 : from_file(a, b, off, (char *)p + 24);
		return rc > 0 ? rc : reply(fd, rc, 0, 0);
#else
		return reply(fd, FAIL("not on macOS"), 0, 0);
#endif
	}
	case OP_EHREG: { // address, length of a list of CIEs and FDEs ending in a zero word, a pc, 1 if it's a change of the program, unwinders
		uint64_t more[2];
		memcpy(more, p + 16, sizeof more);
		pthread_mutex_lock(&changing);
#ifdef __APPLE__
		one_by_one(__register_frame, a, b);
		int rc = 0;
#else
		int rc = teach(a, b, more[0], p + 32, (n - 32) / sizeof(struct unwinder));
#endif
		if (!more[1]) {
			pthread_mutex_unlock(&changing);
			return reply(fd, rc, 0, 0);
		}
		return reply(fd, changed(rc), 0, 0);
	}
	case OP_PREPARE:
		return reply(fd, prepare((struct redirect *)p, n / sizeof(struct redirect)), 0, 0);
	case OP_ORIGINAL: // after OP_PREPARE
		return reply(fd, original((struct redirect *)p, n / sizeof(struct redirect)), 0, 0);
	case OP_EXPECT: // as in OP_ORIGINAL
		if (n > sizeof expected) return reply(fd, FAIL("too many functions in one save"), 0, 0);
		memcpy(expected, p, n);
		nexpected = n / sizeof *expected;
		return reply(fd, 0, 0, 0);
	case OP_MAP: // address, length
		pthread_mutex_lock(&changing);
		return reply(fd, changed(map_at(a, b) ? 0 : FAIL("no free memory there")), 0, 0);
	case OP_COMMIT: { // stop the threads from in here
		uint64_t ns = 0;
		int rc = commit(fd, &ns);
		navoid = 0;
		return reply(fd, rc, &ns, 8);
	}
	case OP_TLS: { // offset in the block, address and length of the initial value
		uint64_t len = 0;
		if (n >= 24) memcpy(&len, p + 16, 8);
		pthread_mutex_lock(&changing);
		return reply(fd, changed(add_thread_local(a, (void *)b, len)), 0, 0);
	}
	case OP_APPLY: // hotcraft has stopped them
		return reply(fd, apply(), 0, 0);
	case OP_STILL:
		still = a != 0;
		return reply(fd, 0, 0, 0);
	case OP_THREAD: { // the one thread hotcraft must not stop
		uint64_t id = thread_id();
		return reply(fd, 0, &id, 8);
	}
	case OP_STACKS:
#ifdef __APPLE__
		return reply(fd, 0, frames, (uint32_t)(stacks() * sizeof *frames));
#else
		return expose(fd); // used only where hotcraft can't stop the threads itself
#endif
#ifdef __APPLE__
	case OP_THREADS: {
		unsigned char *out = mmap(0, MOST, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON | MAP_NORESERVE, -1, 0);
		if (out == MAP_FAILED) return reply(fd, no_memory(), 0, 0);
		ssize_t got = threads(out);
		int rc = reply(fd, got < 0, out, got < 0 ? 0 : (uint32_t)got);
		munmap(out, MOST);
		return rc;
	}
#endif
	case OP_HOLD: { // 1 = hold a thread, milliseconds
		uint64_t v[4] = {(uint64_t)hold(a != 0, b), (uint64_t)safe.called, safe.tid, safe.base};
		return reply(fd, 0, v, sizeof v);
	}
	case OP_CALL: { // function, argument, milliseconds, where its library is or 0
		uint64_t ms = 0, in = 0;
		if (n >= 32) memcpy(&ms, p + 16, 8), memcpy(&in, p + 24, 8);
		int rc = call_in(in, a, b, ms);
		uint64_t v = rc == 1;
		return reply(fd, rc < 0, &v, 8);
	}
	case OP_AVOID: // first and last address of each piece of code
		if (n > sizeof avoid) return reply(fd, FAIL("too much old code to look for"), 0, 0);
		memcpy(avoid, p, n);
		navoid = n / sizeof *avoid;
		return reply(fd, 0, 0, 0);
	case OP_MARK: { // 1 = from the next jump on, how many hooks, those with their arguments, a note
		uint64_t hooks = b * sizeof *next.later;
		if (b > sizeof next.later / sizeof *next.later || n < 16 + hooks || n - 16 - hooks > sizeof next.note)
			return reply(fd, FAIL("the program has too many hooks"), 0, 0);
		pthread_mutex_lock(&changing);
		memset(&next, 0, sizeof next);
		next.pending = a, next.n = b;
		memcpy(next.later, p + 16, hooks);
		memcpy(next.note, p + 16 + hooks, n - 16 - hooks);
		if (!a) leave(&next);
		return reply(fd, changed(0), 0, 0);
	}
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
		return send_memory(fd, a, b);
	case OP_IMAGES:
		return list_images(fd);
	case OP_DLSYM_IN: { // where a library is, symbol
		uint64_t v = 0;
		void *lib = n > 8 ? keep(a) : 0;
		if (lib) {
			v = (uint64_t)(uintptr_t)dlsym(lib, (char *)p + 8);
			unload(lib);
		}
		return reply(fd, 0, &v, 8);
	}
	case OP_KEEP: { // where a library is, which won't be unloaded any more
		uint64_t v = keep(a) != 0;
		return reply(fd, 0, &v, 8);
	}
	case OP_POOL: { // from, to or 0 = right there, size, what forks have
		uint64_t v = a, size = 0;
		if (n >= 24) memcpy(&size, p + 16, 8);
		pthread_mutex_lock(&changing);
		int rc = changed(b ? pool_near(a, b, size, (const uint64_t *)(const void *)(p + 24), n < 24 ? 0 : (n - 24) / 16, &v) : map_at(a, size) ? 0 : FAIL("the memory for new code is in use"));
		return reply(fd, rc, &v, 8);
	}
	case OP_HOLD_LOADS:
		pthread_mutex_lock(&changing);
		__atomic_store_n(&holding, (uint32_t)a, __ATOMIC_SEQ_CST);
		return reply(fd, changed(0), 0, 0);
	case OP_CLAIM: {
		pthread_mutex_lock(&waiting_lock);
		uint64_t v = waiting;
		claimed = now_ns();
		pthread_mutex_unlock(&waiting_lock);
		return reply(fd, 0, &v, 8);
	}
	case OP_BEGUN:
		begun = 1;
		return reply(fd, 0, 0, 0);
	case OP_GO:
		if ((int32_t)((uint32_t)a - answered) > 0) __atomic_store_n(&answered, (uint32_t)a, __ATOMIC_SEQ_CST);
		return reply(fd, 0, 0, 0);
	case OP_POINTERS: { // first and last address of each piece of memory
		ssize_t got = pointers((struct piece *)p, n / sizeof(struct piece));
		return reply(fd, got < 0, found, got < 0 ? 0 : (uint32_t)((size_t)got * sizeof *found));
	}
	case OP_RESUME:
		return reply(fd, crash_release(p, n), 0, 0);
	case OP_SETTLE: { // 1 = wait for threads that are still looking where they are
		uint64_t v[2] = {applied, (uint64_t)crashes()};
		if (crash_settle(fd, a != 0)) return -1;
		return reply(fd, 0, v, sizeof v);
	}
	case OP_CRASHED:
		a = (uint64_t)crash_at(a);
		return reply(fd, 0, &a, 8);
	case OP_SPARE: {
		struct spare s;
		find_spare(&s);
		return reply(fd, 0, &s, sizeof s);
	}
	case OP_BEGIN: {
		int rc = begin(p, n);
		if (reply(fd, rc, 0, 0) && !rc) return -1;
		if (rc) _exit(1); // with half of the changes
		return 0;
	}
	}
	(void)FAIL("unknown request %u", op);
	return reply(fd, 1, 0, 0);
}

static void hang_up(int fd) {
	pthread_mutex_lock(&changing);
	if (is_ours(fd)) close(fd);
	link_to.fd = -1;
	pthread_mutex_unlock(&changing);
}

#ifdef __APPLE__
enum { OFTEN = 1000 };

// alone reports whether only the agent's threads keep the program from ending.
static int alone(void) {
	thread_act_array_t list;
	mach_msg_type_number_t n;
	if (pthread_main_np() || task_threads(mach_task_self(), &list, &n)) return 0;
	for (mach_msg_type_number_t i = 0; i < n; i++) mach_port_deallocate(mach_task_self(), list[i]);
	mach_vm_deallocate(mach_task_self(), (mach_vm_address_t)list, n * sizeof *list);
	return n == (safe.own ? 2 : 1);
}
#else
enum { OFTEN = -1 };
static int alone(void) { return 0; } // hotcraft looks from outside, and closes the connection
#endif

// requests carries them out until hotcraft is gone, or lets the program begin.
static int requests(int fd) {
	uint32_t head[2];
	uint64_t seen = joined ? adds() : 0;
	uint32_t told = 0;
	still = 0;
	for (;;) {
		int called = !still && ours(0) && ours(1);
		struct pollfd in[2] = {{fd, POLLIN, 0}, {called ? wake[0] : -1, POLLIN, 0}};
		int look = joined && !still && __atomic_load_n(&holding, __ATOMIC_SEQ_CST);
		if (begun) __atomic_store_n(&begun, 2, __ATOMIC_SEQ_CST);
		if (still) {
			in[0].revents = POLLIN;
		} else if (poll(in, 2, look || !called ? 100 : OFTEN) < 0) {
			if (errno == EINTR) continue;
			break;
		}
		if (!is_ours(fd) || alone()) break;
		char c[64];
		if (in[1].revents && ours(0)) (void)!read(wake[0], c, sizeof c);
		uint64_t before = seen;
		if (look) seen = adds();
		// A library was loaded. Unless joined, a thread waits in dlopen.
		uint32_t note[3] = {2, 4, __atomic_load_n(&asked, __ATOMIC_SEQ_CST)};
		if ((note[2] != told || seen != before) && write_full(fd, note, sizeof note)) break;
		told = note[2];
		if (crash_tell(fd)) break;
		if (!in[0].revents) continue;
		if (read_full(fd, head, sizeof head) || !is_ours(fd)) break;
		// OP_APPLY comes while the other threads are stopped. One of them may
		// hold malloc's lock. OP_POINTERS must not find what is left of a patch.
		static unsigned char small[256];
		size_t size = (size_t)head[1] + 1;
		unsigned char *buf = size <= sizeof small ? small : mmap(0, size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		if (buf == MAP_FAILED) {
			(void)no_memory();
			if (skip(fd, head[1]) || reply(fd, 1, 0, 0)) break;
			continue;
		}
		if (read_full(fd, buf, head[1])) break;
		buf[head[1]] = 0;
		used |= uses(head[0], buf, head[1]);
		int rc = handle(fd, head[0], buf, head[1]);
		if (buf != small) munmap(buf, size);
		else memset(small, 0, sizeof small);
		if (rc) break;
		if (head[0] == OP_BEGIN) return 1;
	}
	__atomic_store_n(&holding, 0, __ATOMIC_SEQ_CST);
	crash_end();
	hang_up(fd); // hotcraft is gone; the program goes on with the code it has
	finish();
	__atomic_store_n(&begun, 2, __ATOMIC_SEQ_CST);
	return 0;
}

// rest makes the agent ready for another hcc.
static void rest(void) {
	if (!joined || used) return;
	drop_pool();
	self.pool = 0;
	for (size_t i = 0; i < nimages; i++) free(images[i].name); // their files may be others by then
	free(images);
	images = 0, nimages = room = 0;
	last_id = first_ids = 0;
	applied = changes = 0;
	__atomic_store_n(&hotcraft_idle, 1, __ATOMIC_SEQ_CST);
}

static void *serve(void *arg) {
	name_thread("hotcraft");
	requests((int)(intptr_t)arg);
	rest();
	return 0;
}

static int greet(int fd) {
	page_size = self.page = (uint64_t)sysconf(_SC_PAGESIZE);
	self.pid = self.root = (uint64_t)(served = getpid());
	self.pool_size = POOL_SIZE;
	self.at_frame = (uint64_t)(uintptr_t)at_frame;
	safe.pid = getpid();
	agent_init();
	int failed = refresh(0) && no_memory();
	self.first_images = first_ids;
	failed = failed || find_program(&self) || make_pool(&self);
	if (!reply(fd, failed, &self, sizeof self) && !failed) return 0;
	hang_up(fd);
	rest();
	return -1;
}

static int held; // the program has to wait until hotcraft has changed it

static int on_link(int fd) {
	struct stat st;
	link_to.ino = fstat(fd, &st) ? 0 : st.st_ino;
	return link_to.fd = fd;
}

// from_hcc is false if somebody else has taken the path since hcc ended.
static int from_hcc(int fd) {
#ifdef __APPLE__
	uid_t uid;
	gid_t gid;
	return !getpeereid(fd, &uid, &gid) && (uid == geteuid() || !uid);
#else
	struct ucred c;
	socklen_t n = sizeof c;
	return !getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &c, &n) && (c.uid == geteuid() || !c.uid);
#endif
}

// dial connects, and doesn't wait for that with O_NONBLOCK.
static int dial(int mode) {
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	memcpy(sa.sun_path, link_to.path, sizeof sa.sun_path);
	int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
	if (fd < 0) return -1;
	fd = aside(fd);
	quiet(fd);
	int was = fcntl(fd, F_GETFL);
	struct timeval limit = {1, 0}, none = {0, 0}; // Linux waits while the other side's queue is full
	setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &limit, sizeof limit);
	if (!fcntl(fd, F_SETFL, was | mode) && !connect(fd, (struct sockaddr *)&sa, sizeof sa) && !fcntl(fd, F_SETFL, was) && from_hcc(fd)) {
		setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &none, sizeof none);
		return on_link(fd);
	}
	close(fd);
	return -1;
}

// wait_begun waits until the agent only waits for hotcraft, but not for more than
// a second or two. The program's own code comes next, and it may restrict what
// all threads can do (seccomp): what the agent did then would end the program.
static void wait_begun(void) {
#ifdef __linux__
	for (int i = 0; i < 10000 && __atomic_load_n(&begun, __ATOMIC_SEQ_CST) != 2; i++) usleep(100);
#endif
}

static int start_serving(int fd) {
	// The agent's thread takes no signals, so the program's handlers run
	// where they always did.
	sigset_t all, old;
	sigfillset(&all);
	pthread_sigmask(SIG_SETMASK, &all, &old);
	pthread_t t;
	int rc = pthread_create(&t, 0, serve, (void *)(intptr_t)fd);
	pthread_sigmask(SIG_SETMASK, &old, 0);
	if (rc) {
		reply(fd, FAIL("the program can't start a thread: %s", strerror(rc)), 0, 0);
		hang_up(fd);
	} else {
		pthread_detach(t);
	}
	return rc;
}

static int enter(int fd) {
	if (open_wake()) {
		hang_up(fd);
		return -1;
	}
	if (greet(fd)) return -1;
	if (held && !requests(fd)) return -1;
	sigset_t mask;
	if (!pthread_sigmask(SIG_SETMASK, 0, &mask)) crash_init(&mask);
	int rc = start_serving(fd);
	if (rc) crash_end();
	return rc;
}

static void before_fork(void) {
	pthread_mutex_lock(&changing);
	pthread_mutex_lock(&images_lock);
}

static void in_parent(void) {
	pthread_mutex_unlock(&images_lock);
	pthread_mutex_unlock(&changing);
}

// in_child connects a fork to hotcraft as a process of its own. All that could
// disturb the program happens here, before it goes on: it may be about to close
// its files, for example.
static void in_child(void) {
	int saved = errno, fd = link_to.fd;
	changing = (pthread_mutex_t)PTHREAD_RECURSIVE_MUTEX_INITIALIZER; // its owner had another thread id
	images_lock = (pthread_mutex_t)PTHREAD_RECURSIVE_MUTEX_INITIALIZER;
	closing_lock = (pthread_mutex_t)PTHREAD_MUTEX_INITIALIZER;
	waiting_lock = (pthread_mutex_t)PTHREAD_MUTEX_INITIALIZER;
	if (is_ours(fd)) close(fd);
	link_to.fd = -1;
	nstopped = 0;
#ifdef __linux__
	reporting = 0;
	see_main();
#endif
	pthread_mutex_init(&safe.lock, 0);
	pthread_cond_init(&safe.wake, 0);
	safe.pid = 0;
	safe.want = safe.held = safe.own = 0;
	safe.state = IDLE;
	left.n = next.n = 0; // the program's own hooks do that
	crash_forget();
	uint32_t hold_loads = holding;
	holding = asked = answered = waiting = 0;
	claimed = 0;
	for (int i = 0; i < 2; i++)
		if (ours(i)) close(wake[i]);
	wake[0] = wake[1] = -1;
	if (!self.last_image) self.last_image = last_id;
	self.newest_image = last_id;
	// What another thread was doing to the libraries never ends here.
	if (fd >= 0 && !opening && closing == closed && !before && (fd = dial(O_NONBLOCK)) >= 0) {
		self.pid = (uint64_t)(served = getpid());
		self.changes = changes;
		if (reply(fd, 0, &self, sizeof self)) {
			hang_up(fd);
		} else {
			// Later, it could take the number of a file that the program expects.
			take_signal(SIGURG); // ignored by default, so a late one doesn't end what the fork runs with exec
			if (!open_wake()) holding = hold_loads;
			begun = 1;
			if (start_serving(fd)) holding = 0;
			else wait_begun();
		}
	}
	errno = saved;
}

static void follow_forks(void) {
	if (dlsym(RTLD_DEFAULT, "__tsan_init")) return; // it ends a fork that starts a thread
	// An allocator with fork handlers of its own registers them when it is
	// first used, and they have to run before in_child.
	void *volatile p = malloc(1);
	free(p);
	pthread_atfork(before_fork, in_parent, in_child);
}

// hotcraft_connect is what a debugger calls after loading the agent into a
// program that is already running.
__attribute__((visibility("default"))) int hotcraft_connect(const char *path) {
	hotcraft_idle = 0;
	snprintf(link_to.path, sizeof link_to.path, "%s", path);
	int fd = dial(0);
	return fd < 0 ? -1 : enter(fd);
}

#ifdef __linux__
struct attached {
	int fd, file; // file is this library, if it was loaded for this
	void *mem;
	size_t size;
};

// hotcraft_attach is the rest of a thread that hotcraft started in a program
// that is already running.
__attribute__((visibility("default"))) void *hotcraft_attach(const struct attached *p) {
	struct attached a = *p;
	char c;
	hotcraft_idle = 0;
	if (greet(on_link(a.fd))) return 0;
	crash_init(0);
	// The first request comes when hotcraft is done with the memory it used.
	if (recv(a.fd, &c, 1, MSG_PEEK) == 1) munmap(a.mem, a.size);
	return serve((void *)(intptr_t)a.fd);
}
#endif

// leave_list takes this library out of a list of those to preload.
static void leave_list(const char *var, const char *separators) {
	const char *now = getenv(var), *us;
	Dl_info info;
	if (!now || !dladdr(&link_to, &info) || !info.dli_fname) return;
	us = strrchr(info.dli_fname, '/');
	us = us ? us + 1 : info.dli_fname;
	size_t n = strlen(us);
	char *list = strdup(now), *p = list;
	while (list && *p) {
		size_t len = strcspn(p, separators);
		int more = p[len] != 0;
		if (len < n || memcmp(p + len - n, us, n) || (len > n && p[len - n - 1] != '/')) {
			p += len + more;
			continue;
		}
		if (!more && p > list) p[-1] = 0;
		memmove(p, p + len + more, strlen(p + len + more) + 1);
	}
	if (list && *list) setenv(var, list, 1);
	else unsetenv(var);
	free(list);
}

__attribute__((constructor)) static void start(void) {
	const char *path = getenv("HOTCRAFT_SOCKET");
	if (!path) return;
	snprintf(link_to.path, sizeof link_to.path, "%s", path);
	int fd = dial(0);
	if (fd < 0) return;
	struct knock k = {.pid = (uint64_t)getpid()};
	which_file(&k);
	char yes;
	if (reply(fd, 0, &k, sizeof k) || read_full(fd, &yes, 1)) {
		hang_up(fd); // it isn't the program, but it may start it
		return;
	}
	held = getenv("HOTCRAFT_HOLD") != 0;
	unsetenv("HOTCRAFT_HOLD");
	if (!(yes & 4)) { // else what this one starts has to knock too
		unsetenv("HOTCRAFT_SOCKET");
		leave_list("DYLD_INSERT_LIBRARIES", ":");
		leave_list("LD_PRELOAD", ": ");
	}
	joined = 0;
	page_size = (uint64_t)sysconf(_SC_PAGESIZE);
	remember();
	if (enter(fd)) return;
	follow_forks();
	if (yes & 2) wait_begun();
}
