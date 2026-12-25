#pragma once
#include <atomic>
#include <string>

extern std::atomic<int> built, gone;

struct Held {
	std::string text;
	explicit Held(int n) : text(100, 'x') { text += std::to_string(n), built++; }
	~Held() { gone++; }
};

int computed(int n);
int from_other();
extern "C" int from_c(void);
// HEADER
