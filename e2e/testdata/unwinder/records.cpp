#include <cstdint>
#include <cstring>

static int entries = 0, wrong = 0;

extern "C" {
void _Unwind_Find_FDE() {}

void __unw_add_dynamic_fde(uintptr_t p) {
	uint32_t id;
	memcpy(&id, (const char *)p + 4, 4);
	id ? entries++ : wrong++;
}

void __register_frame(const void *) { wrong++; }

int records() { return entries; }

int records_wrong() { return wrong; }
}
