#pragma once
#include <functional>
#include <string>
#include <vector>

// A list that the linker puts together from all files.
#ifdef __APPLE__
#define NUMBER __attribute__((used, section("__DATA,numbers"))) static const int
extern const int numbers[] __asm("section$start$__DATA$numbers");
extern const int numbers_end[] __asm("section$end$__DATA$numbers");
#else
#define NUMBER __attribute__((used, section("numbers"))) static const int
extern const int numbers[] __asm("__start_numbers");
extern const int numbers_end[] __asm("__stop_numbers");
#endif

struct Point {
	int x = 1, y = 2;
};

struct Animal {
	int legs = 4;
	virtual ~Animal() {}
	virtual std::string noise() const { return "..."; }
};

struct Dog : Animal {
	std::string noise() const override;
};

template <class T> struct Count {
	static std::vector<T> all;
};
template <class T> std::vector<T> Count<T>::all(2, T(1));

inline int visits(int by) {
	static int n = 10;
	return n += by;
}

// Says in which order the startup code runs.
int note(const char *what);

extern "C" {
extern Point origin;
extern const int sizes[];
int c_total(void);
}
extern thread_local int per_thread;
extern int level;
int first(), second(), third();
std::string zoo();
std::function<int(int)> adder(int n);
