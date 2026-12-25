#pragma once
#include <cstdio>
#include <cstdlib>
#include <map>
#include <string>
#include <vector>

inline void note(const char *what, const std::string &name) {
	const char *path = std::getenv("NOTES"); // main sets it
	if (!path) return;
	FILE *f = std::fopen(path, "a");
	std::fprintf(f, "%s %s\n", what, name.c_str());
	std::fclose(f);
}

struct Track {
	std::string name;
	int n;
	Track(const std::string &name, int n) : name(name), n(n) { note("built", name); }
	~Track() { note("destroyed", name); }
};

template <class T> struct Holder {
	static Track track;
	static int get() { return 1; }
};

int counted();
int from_other();
// HEADER
