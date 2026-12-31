#pragma once
#include <functional>

using Fn = std::function<int(int)>;

inline Fn *shared(Fn *to, int a) {
	*to++ = [a](int x) { return x + a + 7081; };
	return to;
}
