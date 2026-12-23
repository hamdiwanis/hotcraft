// 64 tiny functions that every worker thread calls all the time.
#define ADD 1
#define F(n) static int h##n(int x) { return x + ADD; }
#define F8(n) F(n##0) F(n##1) F(n##2) F(n##3) F(n##4) F(n##5) F(n##6) F(n##7)
F8(0) F8(1) F8(2) F8(3) F8(4) F8(5) F8(6) F8(7)

#define G8(n) h##n##0, h##n##1, h##n##2, h##n##3, h##n##4, h##n##5, h##n##6, h##n##7,
extern int (*const hots[64])(int);
int (*const hots[64])(int) = {G8(0) G8(1) G8(2) G8(3) G8(4) G8(5) G8(6) G8(7)};
