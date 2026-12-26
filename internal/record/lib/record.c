// Loaded into every process of a build on Linux. It writes down what the
// process was started with, and leaves it to hotcraft to understand that.
#define _GNU_SOURCE
#include <fcntl.h>
#include <limits.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

enum { ROOM = 16 << 20 }; // the kernel allows 6 MiB of arguments
static const uint32_t TEXT = 1u << 31, VARIABLE = 1u << 30;
static const char *const kept[] = {KEPT}; // starts of variables

struct buffer {
	char *data;
	size_t used; // ROOM if something didn't fit
};

static void add(struct buffer *b, const void *from, size_t n) {
	if (n >= ROOM - b->used) {
		b->used = ROOM;
		return;
	}
	memcpy(b->data + b->used, from, n);
	b->used += n;
}

static void field(struct buffer *b, const char *from, size_t n, uint32_t mark) {
	uint32_t size = (uint32_t)n | mark;
	add(b, &size, sizeof size);
	add(b, from, n);
}

static void load(struct buffer *b, int fd) {
	ssize_t n;
	while (b->used < ROOM && (n = read(fd, b->data + b->used, ROOM - b->used)) > 0) b->used += (size_t)n;
}

// text adds what a file with more arguments has: it may be gone after the
// command. Reading a pipe would take it away from the command.
static void text(struct buffer *b, const char *path) {
	int fd = open(path, O_RDONLY | O_CLOEXEC | O_NONBLOCK);
	struct stat st;
	if (fd >= 0 && fstat(fd, &st) == 0 && S_ISREG(st.st_mode)) {
		size_t head = b->used;
		uint32_t size = 0;
		add(b, &size, sizeof size);
		load(b, fd);
		if (b->used < ROOM) {
			size = (uint32_t)(b->used - head - sizeof size) | TEXT;
			memcpy(b->data + head, &size, sizeof size);
		}
	}
	if (fd >= 0) close(fd);
}

static void record(int log, struct buffer *args, struct buffer *out) {
	static char cwd[PATH_MAX];
	const char *program = (const char *)getauxval(AT_EXECFN);
	int fd = open("/proc/self/cmdline", O_RDONLY | O_CLOEXEC);
	if (fd < 0) return;
	load(args, fd);
	close(fd);
	if (!program || !getcwd(cwd, sizeof cwd)) return;
	uint32_t size = 0;
	add(out, &size, sizeof size);
	field(out, program, strlen(program), 0);
	field(out, cwd, strlen(cwd), 0);
	for (char **v = environ; *v; v++)
		for (size_t i = 0; i < sizeof kept / sizeof *kept; i++)
			if (!strncmp(*v, kept[i], strlen(kept[i]))) field(out, *v, strlen(*v), VARIABLE);
	for (size_t i = 0, n; i < args->used; i += n + 1) {
		const char *arg = args->data + i;
		n = strnlen(arg, args->used - i);
		field(out, arg, n, 0);
		if (n > 1 && arg[0] == '@') text(out, arg + 1);
	}
	if (out->used == ROOM) return;
	size = (uint32_t)(out->used - sizeof size);
	memcpy(out->data, &size, sizeof size);
	// One write, so that the commands of a parallel build don't mix.
	ssize_t n = write(log, out->data, out->used);
	(void)n;
}

// ours is false if somebody else has taken the path since hcc ended.
static int ours(int log) {
	struct stat st;
	return !fstat(log, &st) && S_ISREG(st.st_mode) && st.st_uid == geteuid() && st.st_nlink == 1;
}

__attribute__((constructor)) static void start(void) {
	const char *path = getenv("HOTCRAFT_RECORD");
	int log = path ? open(path, O_WRONLY | O_APPEND | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK) : -1;
	if (log < 0) return;
	char *room = ours(log) ? mmap(NULL, 2 * ROOM, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0) : MAP_FAILED;
	if (room != MAP_FAILED) {
		struct buffer args = {room, 0}, out = {room + ROOM, 0};
		record(log, &args, &out);
		munmap(room, 2 * ROOM);
	}
	close(log);
}
