#include "shared.h"
#include <stdexcept>

struct Part {
	int size;
};

static Part part = {40};

extern "C" int plugin_value() {
	try {
		throw std::out_of_range("a long enough text for the heap");
	} catch (const std::exception &e) {
		return part.size + 1;
	}
}
