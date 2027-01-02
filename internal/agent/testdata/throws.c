// What the agent sees of a thread's calls.
#include "../lib/agent.c"
#include "../lib/crash.c"

void set_up(void) { agent_init(); }

// glance returns whether a thread is in a piece of code or returns to it, or -1 if
// the agent can't tell.
int glance(uint64_t id, uint64_t from, uint64_t to) {
	size_t end = stacks();
	for (uint64_t *t = frames; t < frames + end; t += 6 + t[5]) {
		if (t[0] != id) continue;
		for (uint64_t *at = t + 6; at < t + 6 + t[5]; at++)
			if (*at >= from && *at <= to) return 1;
		return t[2] ? -1 : 0;
	}
	return -1;
}
