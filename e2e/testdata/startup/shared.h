#pragma once
#include <string>
#include <vector>

// Compilers may emit different code for the same function in different
// files. This makes sure they do.
template <class T> T twice(T x) {
#ifdef OTHER_FILE
	int pad = 1;
	(void)pad;
#endif
	return x + x;
}
std::string other(int n);
__attribute__((visibility("hidden"))) int hidden(int n);
