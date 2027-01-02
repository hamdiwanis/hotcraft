// Just enough of Mach to run macOS code of the agent on another system.
#include "common.c"
#undef __x86_64__
#undef __aarch64__
#define __aarch64__ 1

typedef int kern_return_t, vm_prot_t, task_t;
typedef unsigned natural_t, mach_msg_type_number_t, thread_act_t, *thread_act_array_t;
typedef uint64_t mach_vm_address_t, mach_vm_size_t;
typedef struct { int protection, user_tag, share_mode, external_pager, shadow_depth; } vm_region_submap_short_info_data_64_t, *vm_region_recurse_info_t;
typedef struct { uint64_t __x[29], fp, lr, sp, pc; } arm_thread_state64_t, *thread_state_t;
typedef struct { uint64_t thread_id; } thread_identifier_info_data_t;
struct used { int seconds, microseconds; };
typedef struct { struct used user_time, system_time; } thread_basic_info_data_t;
typedef void *thread_info_t;
enum { FALSE, VM_PROT_READ, VM_PROT_WRITE, VM_PROT_EXECUTE = 4, VM_PROT_COPY = 16, VM_MEMORY_MALLOC = 1, VM_MEMORY_STACK = 30, VM_INHERIT_COPY = 1 };
#define SHARED_REGION_BASE_ARM64 0x180000000ull
#define SHARED_REGION_SIZE_ARM64 0x100000000ull
enum { SM_EMPTY = 7, VM_PAGE_QUERY_PAGE_PRESENT = 1, VM_PAGE_QUERY_PAGE_DIRTY = 8, VM_PAGE_QUERY_PAGE_PAGED_OUT = 16, VM_PAGE_QUERY_PAGE_COPIED = 32, VM_PAGE_QUERY_PAGE_EXTERNAL = 128 };
#define mach_vm_page_range_query(...) 1
enum { VM_FLAGS_FIXED = 0, VM_FLAGS_ANYWHERE = 1, VM_FLAGS_OVERWRITE = 0x4000 };
enum { VM_REGION_SUBMAP_SHORT_INFO_COUNT_64, ARM_THREAD_STATE64, ARM_THREAD_STATE64_COUNT, THREAD_BASIC_INFO, THREAD_BASIC_INFO_COUNT, THREAD_IDENTIFIER_INFO, THREAD_IDENTIFIER_INFO_COUNT };
#define arm_thread_state64_get_pc(s) (s).pc
#define arm_thread_state64_get_lr(s) (s).lr
#define arm_thread_state64_get_fp(s) (s).fp
#define arm_thread_state64_get_sp(s) (s).sp

static int calls, fails, lasts, mapped_pages; // the calls that fail: the first one, and how many
static int failing(void) { return ++calls >= fails && calls < fails + lasts; }

static task_t mach_task_self(void) { return 1; }
static thread_act_t mach_thread_self(void) { return 99999; }
static void sys_icache_invalidate(void *at, size_t n) { (void)at, (void)n; }

static kern_return_t mach_vm_allocate(task_t t, mach_vm_address_t *at, mach_vm_size_t n, int flags) {
	(void)t, (void)flags;
	if (failing()) return 3;
	mapped_pages++;
	*at = (uintptr_t)mmap(0, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	return 0;
}

static kern_return_t mach_vm_deallocate(task_t t, mach_vm_address_t at, mach_vm_size_t n) {
	(void)t, mapped_pages--;
	return munmap((void *)at, n);
}

static kern_return_t mach_vm_protect(task_t t, mach_vm_address_t at, mach_vm_size_t n, int max, vm_prot_t prot) {
	(void)t, (void)at, (void)n, (void)max, (void)prot;
	return failing() ? 2 : 0;
}

static kern_return_t mach_vm_remap(task_t t, mach_vm_address_t *at, mach_vm_size_t n, uint64_t mask, int flags, task_t from_task, mach_vm_address_t from,
				   int copy, vm_prot_t *cur, vm_prot_t *max, int inherit) {
	(void)mask, (void)from_task, (void)copy, (void)cur, (void)max, (void)inherit;
	if (flags & VM_FLAGS_ANYWHERE) {
		kern_return_t kr = mach_vm_allocate(t, at, n, flags);
		if (kr) return kr;
	} else if (failing())
		return 3;
	memcpy((void *)*at, (void *)from, n);
	return 0;
}

static int late; // the program makes its stack before this look at the memory

// A stack of a thread, and one that the program made.
static uint64_t made[4096] __attribute__((aligned(4096))), own[512] __attribute__((aligned(4096)));

static kern_return_t mach_vm_region_recurse(task_t t, mach_vm_address_t *at, mach_vm_size_t *n, natural_t *depth, vm_region_recurse_info_t info, mach_msg_type_number_t *c) {
	(void)t, (void)depth, (void)c;
	int first = (uintptr_t)made < (uintptr_t)own;
	if (!*at && late) late--;
	for (int i = 0; i < 2; i++) {
		int is_made = first == !i;
		uint64_t from = is_made ? (uintptr_t)made : (uintptr_t)own, size = is_made ? sizeof made : sizeof own;
		if (*at >= from + size || (is_made && late)) continue;
		*at = from, *n = size;
		info->protection = VM_PROT_READ | VM_PROT_WRITE, info->user_tag = is_made ? VM_MEMORY_STACK : 1, info->share_mode = info->external_pager = info->shadow_depth = 0;
		return 0;
	}
	return 1;
}

static kern_return_t mach_vm_read_overwrite(task_t t, mach_vm_address_t at, mach_vm_size_t n, mach_vm_address_t to, mach_vm_size_t *got) {
	(void)t;
	if ((at < (uintptr_t)made || at + n > (uintptr_t)made + sizeof made) && (at < (uintptr_t)own || at + n > (uintptr_t)own + sizeof own)) return 1;
	memcpy((void *)to, (void *)at, *got = n);
	return 0;
}

enum { THREADS = 8 };
static arm_thread_state64_t states[THREADS];
static int nthreads, silent = -1, going = -1; // one whose state can't be read, and one that can't be stopped

static kern_return_t task_threads(task_t t, thread_act_array_t *list, mach_msg_type_number_t *n) {
	static thread_act_t all[MANY + 2] = {99999};
	(void)t;
	mapped_pages++;
	for (int i = 0; i < nthreads; i++) all[i + 1] = (thread_act_t)i;
	*list = mmap(0, sizeof all, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	memcpy(*list, all, sizeof all);
	return *n = (mach_msg_type_number_t)nthreads + 1, 0;
}

static kern_return_t thread_suspend(thread_act_t i) { return (int)i == going; }
static kern_return_t thread_resume(thread_act_t i) { return (void)i, 0; }
static kern_return_t mach_port_deallocate(task_t t, thread_act_t i) { return (void)t, (void)i, 0; }

static kern_return_t thread_get_state(thread_act_t i, int kind, thread_state_t s, mach_msg_type_number_t *n) {
	(void)kind, (void)n;
	*s = states[i % THREADS];
	return (int)i == silent;
}

static kern_return_t thread_info(thread_act_t i, int kind, thread_info_t out, mach_msg_type_number_t *n) {
	(void)n;
	if (kind == THREAD_IDENTIFIER_INFO) ((thread_identifier_info_data_t *)out)->thread_id = i + 1;
	else *(thread_basic_info_data_t *)out = (thread_basic_info_data_t){{0, 5}, {0, 2}};
	return 0;
}

#include "macos.c.part"

// library makes one with three functions, which begin at 0x400 and every 0x40 after it.
// The first is unlinked, the second one is too but for its table, and the third sets the frame pointer.
static uint64_t library(int compressed) {
	static uint32_t room[2][2048] __attribute__((aligned(4096)));
	uint32_t *at = room[compressed], *info = at + 0x800 / 4, *page = info + 0x100 / 4;
	const uint32_t dwarf = 0x53000000, plain = 0x04000000, call = 0x94000001, save = 0xa9017bfd, set = 0x910043fd;
	const uint32_t code[3][4] = {{0xd503237f, save, call, 0xd65f03c0}, {save, call}, {save, set, call}};
	for (int i = 0; i < 3; i++) memcpy(at + 0x400 / 4 + i * 16, code[i], sizeof code[i]);
	memcpy(info, (uint32_t[]){1, 0x40, 1, 0, 0, 0x80, 2, 0}, 32);
	info[0x40 / 4] = dwarf;
	memcpy(info + 0x80 / 4, (uint32_t[]){0x400, 0x100, 0, 0x4c0, 0, 0}, 24);
	if (compressed) {
		memcpy(page, (uint32_t[]){3, 3 << 16 | 12, 1 << 16 | 24, 0, 1u << 24 | 0x40, 0x80, plain}, 28);
	} else memcpy(page, (uint32_t[]){2, 3 << 16 | 8, 0x400, dwarf, 0x440, plain, 0x480, dwarf}, 32);
	unwinds[nunwinds++] = (struct unwinds){(uintptr_t)at, (uintptr_t)at + 0x800, (void *)info};
	return (uintptr_t)at + 0x400;
}

// call puts a frame at a place of a stack: where its caller's is, and the return address.
static void call(uint64_t *at, uint64_t *up, uint64_t to) { at[0] = (uintptr_t)up, at[1] = to; }

// hides_callers walks threads in functions of such a library.
static int hides_callers(void) {
	enum { LOOP = 0x1100, START = 0x3300, SIGNED = 0x7a };
	uint32_t *code = (uint32_t *)&made[3000];
	code[0] = 0x94000002, code[1] = 0xd503201f, code[2] = 0xd73f0910;
	uint64_t caller = (uintptr_t)&code[1], other = (uintptr_t)&code[3];
	call(&made[100], 0, START);
	made[60] = (uintptr_t)&made[100], made[61] = caller | (uint64_t)SIGNED << 48;
	made[62] = caller + 4, made[63] = other;
	for (int compressed = 0; compressed < 2; compressed++) {
		uint64_t at = library(compressed);
		call(&made[40 + compressed * 2], &made[100], at + 12);
		uint64_t pc[][3] = {{at + 8, LOOP, 50}, {at + 0x44, LOOP, 50}, {at + 0x88, LOOP, 50}, {LOOP, at + 12, 50}, {LOOP, LOOP, 40 + compressed * 2}, {LOOP, caller | (uint64_t)SIGNED << 48, 70}};
		for (nthreads = 0; nthreads < 6; nthreads++) {
			uint64_t *t = pc[nthreads], deep = t[2] < 50;
			states[nthreads] = (arm_thread_state64_t){.pc = t[0], .lr = t[1], .fp = (uintptr_t)&made[deep ? t[2] : 100], .sp = (uintptr_t)&made[deep ? 30 : t[2]]};
		}
		fwrite((uint64_t[]){at, caller, other}, 8, 3, stdout);
		size_t n = stacks();
		fwrite(&n, 8, 1, stdout);
		fwrite(frames, sizeof *frames, n, stdout);
	}
	return 0;
}

static int crashes(void) { return 0; }
static void *map_at(uint64_t at, uint64_t size) { return (void)at, (void)size, (void *)0; }

static int walks(void) {
	enum { LOOP = 0x1100, MAIN = 0x2200, START = 0x3300, HANDLER = 0x4400 };
	trampoline = 0x5500;
	call(&made[100], &made[200], MAIN);
	call(&made[200], 0, START);
	call(&made[50], &made[100], trampoline + 40);
	call(&own[10], 0, MAIN);
	call(&made[20], (uint64_t *)8, MAIN);
	for (int i = 0; i < 600; i++) call(&made[1000 + 2 * i], i == 599 ? 0 : &made[1002 + 2 * i], MAIN);
	uint64_t *at[THREADS] = {&made[100], &own[10], &made[20], (uint64_t *)16, &made[50], 0, &made[1000], &made[100]};
	for (nthreads = 0; nthreads < THREADS; nthreads++)
		states[nthreads] = (arm_thread_state64_t){.pc = LOOP, .lr = START, .fp = (uintptr_t)at[nthreads], .sp = (uintptr_t)&made[nthreads]};
	states[4].sp = (uintptr_t)own;
	fwrite((uint64_t[]){(uintptr_t)made, (uintptr_t)own}, 8, 2, stdout);
	fwrite(frames, sizeof *frames, stacks(), stdout);
	silent = THREADS - 1;
	fwrite(frames, sizeof *frames, stacks(), stdout);
	silent = -1, going = THREADS - 1;
	fwrite(frames, sizeof *frames, stacks(), stdout);
	// A thread that can be read, and one that can't, may both be in what to avoid.
	avoid[0].from = avoid[0].to = 0x9900, navoid = 1;
	for (nthreads = 1; nthreads <= 2; nthreads++) {
		(void)stop_threads(0, 0);
		uint64_t used = (uint64_t)in_use();
		resume_threads();
		fwrite(&used, sizeof used, 1, stdout);
	}
	return 0;
}

static unsigned char *code, was[4 * 4096], want[4 * 4096];

// attempt writes the jumps while some of the system's calls fail.
static const char *attempt(int from, int count) {
	fails = from, lasts = count, calls = mapped_pages = errbuf[0] = 0;
	memcpy(code, was, sizeof was);
	int rc = write_plan();
	if (mapped_pages) return "leak";
	if (!rc) return memcmp(code, want, sizeof want) ? "wrong" : "written";
	return strstr(errbuf, PARTLY) ? "partly" : memcmp(code, was, sizeof was) ? "changed" : "as before";
}

static int writes(void) {
	page_size = 4096;
	code = mmap(0, sizeof was, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	for (size_t i = 0; i < sizeof was; i++) was[i] = want[i] = (unsigned char)(i * 7);
	const struct { size_t at, n; } put[] = {{40, 4}, {8192, 4}, {4, 4}, {4093, 7}, {8, 4}};
	for (nplan = 0; nplan < sizeof put / sizeof *put; nplan++) {
		plan[nplan].at = (uintptr_t)code + put[nplan].at;
		memset(jumps[nplan], 0xe0 + (int)nplan, 7);
		jumps[nplan][7] = (unsigned char)put[nplan].n;
		memcpy(want + put[nplan].at, jumps[nplan], put[nplan].n);
	}
	puts(attempt(0, 0));
	for (int i = 1, all = calls; i <= all; i++) printf("%s, %s\n", attempt(i, 1), attempt(i, 1000));
	return 0;
}

// copies says for which threads their stacks can be copied.
static int copies(void) {
	unsigned char *out = mmap(0, MOST, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	states[0] = states[1] = (arm_thread_state64_t){.pc = 0x1100, .sp = (uintptr_t)&made[8]};
	nthreads = 2;
	for (int i = 0; i < 3; i++) {
		silent = i == 1 ? 1 : -1, going = i == 2 ? 1 : -1;
		puts(threads(out) > 0 ? "copied" : errbuf);
	}
	silent = going = -1, late = 3;
	puts(threads(out) > 0 ? "copied" : errbuf);
	return 0;
}

// switching says for threads at the end of a throw whether their calls can be seen.
static int switching(void) {
	uint32_t *code = (uint32_t *)&made[3000];
	const uint32_t none = 0xd503201f, ret = 0xd65f03c0, own = 0xa9417bfd, other = 0xa94e741c; // ldp x29, x30, [sp, #16] and ldp x28, x29, [x0, #224]
	const uint32_t last[][3] = {{none, none, none}, {none, own, none}, {none, other, none}, {other, ret, none}, {none, none, other}};
	call(&made[100], 0, 0x3300);
	for (nthreads = 0; nthreads < 5; nthreads++) {
		uint32_t *at = code + 64 * (nthreads + 1);
		memcpy(at - 3, last[nthreads], sizeof last[nthreads]);
		states[nthreads] = (arm_thread_state64_t){.pc = (uintptr_t)at, .lr = 0x1100, .fp = (uintptr_t)&made[100], .sp = (uintptr_t)&made[50]};
	}
	size_t n = stacks();
	for (uint64_t *t = frames; t < frames + n; t += 6 + t[5]) puts(t[2] ? "can't tell" : "seen");
	return 0;
}

static int crowds(void) {
	for (nthreads = MANY; nthreads <= MANY + 1; nthreads++) {
		printf("%d\n", stop_threads(0, 0));
		resume_threads();
	}
	return 0;
}

int main(int argc, char **argv) {
	const char *what = argc > 1 ? argv[1] : "";
	return !strcmp(what, "writes") ? writes() : !strcmp(what, "copies") ? copies() : !strcmp(what, "crowds") ? crowds() : !strcmp(what, "hides") ? hides_callers() : !strcmp(what, "switches") ? switching() : walks();
}
