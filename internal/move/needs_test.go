package move

import (
	"fmt"
	"os/exec"
	"slices"
	"testing"
)

const withPointers = `
extern "C" void frame();
struct Hero { int x; };
struct Painter { Hero *h; long more; Painter(Hero *); ~Painter(); };
Hero *get(Hero **);
void use(Hero *);
void fill(char *);
extern "C" void run(Hero *given) {
	Hero *held = get(0), *unused, *again = get(0);
	Hero *passed;
	get(&passed);
	Hero *all[2] = {held, 0};
	Painter object(held);
	Hero *before_text = get(0);
	use(before_text);
	char text[64];
	fill(text);
	alignas(8) char room[64];
	fill(room);
	for (int n = 0;; n++) {
		Hero *earlier = get(0);
		use(earlier);
		{
			Hero *inside = get(0);
			use(inside);
			Painter gone(inside);
		}
		frame();
		Hero *later = get(0);
		Painter next(later);
		again = before_text = get(0);
		use(again);
		use(before_text);
		use(held);
		use(all[n & 1]);
		if (n < 0) unused = get(0);
		if (n < 0) use(unused);
		use(given);
	}
}
`

func TestNeeds(t *testing.T) {
	for format, cc := range compilers(t) {
		t.Run(format, func(t *testing.T) {
			cc.t = t
			fn, err := cc.compile(withPointers)
			if err != nil {
				t.Fatal(err)
			}
			call := slices.IndexFunc(fn.ins, func(n ins) bool {
				return n.flow == call && callee(fn.refs[uint64(n.off+n.n-4)]) == "frame"
			})
			if call < 0 {
				t.Fatal("no call")
			}
			const fp = 1 << 32
			needs := func(off int64) bool { return fn.Needs(fn.ins[call+1].off, uint64(fp+off-fn.fp), fp) }
			for name, want := range map[string]bool{
				"given": true, "held": true, "all": true, "object": true, "passed": true, "room": true,
				"again": false, "before_text": false, "text": false, "earlier": false, "inside": false, "gone": false, "later": false, "next": false,
				"unused": true, // a round before may have set it
			} {
				v := fn.vars[slices.IndexFunc(fn.vars, func(v *variable) bool { return v.name == name })]
				if got := needs(v.off &^ 7); got != want {
					t.Errorf("%s at %d: %v", name, v.off, got)
				}
			}
			for name, want := range map[string]bool{"object": true, "gone": false, "next": false} {
				if v := fn.vars[slices.IndexFunc(fn.vars, func(v *variable) bool { return v.name == name })]; needs(v.off+8) != want {
					t.Errorf("the second field of %s: %v", name, !want)
				}
			}
			if fn.Keeps(fn.ins[call+1].off) {
				t.Error("no register has a value there")
			}
			if fn.Above(uint64(fp-8-fn.fp), fp) || !fn.Above(uint64(fp-fn.fp), fp) {
				t.Error("the frame ends elsewhere")
			}
			if !needs(fn.body - 8) {
				t.Error("what is below the frame isn't its own")
			}
		})
	}
}

// What a call passes on the stack belongs to its caller's frame.
func TestNeedsArguments(t *testing.T) {
	for format, cc := range compilers(t) {
		t.Run(format, func(t *testing.T) {
			cc.t = t
			fn, err := cc.compile("long f(long, long, long, long, long, long, long, long, long); long run(long n) { return f(1, 2, 3, 4, 5, 6, 7, 8, n); }")
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(fn.ins, func(n ins) bool { return n.flow == call })
			const fp = 1 << 32
			if !fn.Needs(fn.ins[i+1].off, uint64(fp+fn.sp[i]-fn.fp), fp) {
				t.Error("an argument isn't needed")
			}
		})
	}
}

// A register variable is needed until its last use.
func TestKeeps(t *testing.T) {
	for format, cc := range compilers(t) {
		t.Run(format, func(t *testing.T) {
			cc.t = t
			fn, err := cc.compile("void f(void); long g(long); void run(void) { register long kept = g(1); f(); g(kept); f(); }")
			if err != nil {
				t.Fatal(err)
			}
			var got []bool
			for i, n := range fn.ins {
				if n.flow == call {
					got = append(got, fn.Keeps(fn.ins[i+1].off))
					if !fn.arm && (!fn.Called(fn.ins[i+1].off, uint64(1<<32+fn.sp[i]-8-fn.fp), 1<<32) || fn.Called(fn.ins[i+1].off, 1<<32, 1<<32)) {
						t.Errorf("the return address of the call at %d", n.off)
					}
				}
			}
			if want := []bool{false, fn.gcc, false, false}; !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

const scribbled = `
#include <cstdio>
#include <cstdlib>
#include <initializer_list>
#include <string>
#include <vector>
static int count;
static int nplaces;
static char **places;
extern "C" long run(long, struct Big, double);
extern "C" __attribute__((noinline)) int frame() {
	for (long *fp = (long *)__builtin_frame_address(0); nplaces;) {
		long at = fp[1] - (long)run;
		fp = (long *)fp[0];
		if (at < 0 || at > 1 << 16) break;
		for (int i = 0; i < nplaces; i++) {
			char *off;
			if (strtol(places[i], &off, 10) == at) *(long *)((char *)fp + atol(off + 1)) = 0x7171717171717171;
		}
	}
	return ++count;
}
struct Pair { long a, b; };
struct Big { long n[6]; };
struct Text { std::string s; Text(const char *t) : s(t) {} ~Text() { s = "gone"; } const char *get() const { return s.c_str(); } };
struct View { const Text &t; long *n; };
static long sum(std::initializer_list<long> l) { long n = 0; for (long i : l) n += i; return n; }
static long many(long a, long b, long c, long d, long e, long f, long g, long h, Big i) { return frame() * (a + b + c + d + e + f + g * h + i.n[5]); }
static long seven(long a, long b, long c, long d, long e, long f, long g) { return frame() * g; }
static Big big(long n) { frame(); return {{n, n, n, n, n, n + 1}}; }
static std::vector<long> list(long n) { return {n, n + 1, n + 2}; }
static long thrown(long n) { if (frame() % 3 == 0) throw n; return n; }
static const Text &pass(const Text &t) { frame(); return t; }
extern "C" __attribute__((noinline)) long run(long seed, Big given, double ratio) {
	long total = seed, *into = &total, grid[3][2] = {{1, 2}, {3, 4}, {5, 6}};
	Pair p = {1, 2}, copy;
	struct { int a, b; } halves = {1, 2};
	const Text &kept = Text("kept");
	View view = {Text("viewed"), into};
	std::initializer_list<long> values = {seed, seed * 2, frame()};
	auto add = [&](long n) { frame(); total += n; return p.a; };
	long double wide = ratio;
	for (int i = 0; i < 6; i++) {
		long before = frame() + total;
		for (long v : list(before)) total += v + frame();
		for (long v : values) total += v * frame();
		try {
			Text inner("inner");
			total += thrown(before) + inner.s.size();
		} catch (long n) {
			Pair caught = {n, frame()};
			total += caught.a - caught.b;
		}
		switch (i) {
		case 0: { Big b = big(total); total += b.n[5] + frame(); copy = p; break; }
		case 1: total += many(1, total, 3, before, 5, 6, 7, i, given); break;
		case 2: total += pass(Text("argument")).s.size() + sum({total, frame(), 3}); break;
		case 3: { Pair q = {frame(), total}; Pair *r = &q; frame(); total += r->a + copy.b; break; }
		case 4: goto next;
		default: total += add(frame()) + (frame() % 2 ? grid[i % 3][1] : big(3).n[0]);
		}
		p.b += frame() * wide;
		{
			long late = frame() + p.b, *q = &late;
			for (int k = 0; k < 2; k++) grid[k][i & 1] += *q + frame();
		}
	next:
		frame();
		halves.a = i;
		total += halves.b + seven(1, 2, 3, 4, 5, 6, i);
		total += grid[i % 3][0] + kept.s.size() + view.t.s.size() + *view.n % 7 + given.n[i];
	}
	printf("%ld %ld %ld %Lf %s\n", total, p.a, p.b, wide, kept.get());
	return total;
}
int main(int argc, char **argv) {
	places = argv + 1;
	nplaces = argc - 1;
	run(7, {{1, 2, 3, 4, 5, 6}}, 0.5);
}
`

// TestNeedsNot has the program overwrite all places in a frame that a call
// doesn't need, each time that it calls something.
func TestNeedsNot(t *testing.T) { onHost(t, testNeedsNot) }

func testNeedsNot(t *testing.T, cc compiler) {
	for _, option := range []string{"-fstack-protector-all", "-fno-stack-protector"} {
		path, fn, err := cc.built(scribbled, option, cc.library(), "-lm")
		if err != nil {
			t.Fatal(err)
		}
		run := func(places ...string) string {
			out, err := exec.Command(path, places...).CombinedOutput()
			if err != nil {
				t.Errorf("%v\n%s", err, out)
			}
			return string(out)
		}
		const fp = 1 << 32
		var free []string
		all, top := 0, fn.fp
		if fn.arm { // its variables can be above that
			top = 0
		}
		for i, n := range fn.ins[:len(fn.ins)-1] {
			if n.flow != call {
				continue
			}
			at := fn.ins[i+1].off
			for off := fn.body; off < top; off += 8 {
				if all++; !fn.Needs(at, uint64(fp+off-fn.fp), fp) {
					free = append(free, fmt.Sprint(at, ":", off-fn.fp))
				}
			}
		}
		if want, got := run(), run(free...); got != want || len(free) < all/10 {
			t.Errorf("%s: %d of %d places are free: want %s, got %s", option, len(free), all, want, got)
		}
	}
}
