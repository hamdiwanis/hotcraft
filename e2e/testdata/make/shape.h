#pragma once
struct Shape {
	int side;
	virtual int area() const;
};
inline int twice(int x) { return x * 2; }
