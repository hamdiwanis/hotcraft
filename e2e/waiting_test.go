package e2e

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"
	"time"
)

// A coroutine that waits ends with the code it began with, and one that begins
// after the save has the new code.
func TestWaitingCoroutines(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"-O0", "-O2"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "waiting", func(string) []string { return []string{"-std=c++20", "-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			want := state{"old": "1000", "new": "2000", "member": "19", "lambda": "7", "inside": "500", "sum": "13", "bad": "0", "olds": "20", "order": "1", "pid": first["pid"]}
			check := func(name string) {
				t.Helper()
				var now state
				a.poll(name, func() bool { now = a.next(); return now.num("waiting") == 100 && now["sum"] == want["sum"] })
				for k, v := range want {
					if now[k] != v {
						t.Errorf("%s: %s=%s, want %s", name, k, now[k], v)
					}
				}
				n := now.num("tick")
				if deep := 10 * (50 + n/2*(1-n%2*2)); now.num("deep") != deep && want["deep"] == "" {
					t.Errorf("%s: deep=%s in tick %d, want %d", name, now["deep"], n, deep)
				}
				if now.num("caught") != n-99 {
					t.Errorf("%s: %s caught in tick %d", name, now["caught"], n)
				}
			}
			check("no edit")
			var all []string
			for _, c := range []struct{ name, begun, old, new, key, value string }{
				{"a value", "count(int)", "i++) co_yield shown(from + i);", "i++) co_yield shown(from + i + 5);", "new", "2005"},
				{"other variables", "count(int)", "int i = 0;; i++) co_yield shown(from + i + 5);", "long i = 0, by = from * 2;; i++, by++) co_yield shown(by + i - 1);", "new", "3999"},
				{"another place to wait", "count(int)", "Mark m;\n\tfor (long", "co_yield 77;\n\tMark m, more;\n\tfor (long", "new", "77"},
				{"a member with parameters to destroy", "times(", "co_yield by * *n +", "co_yield 2 * by * *n +", "member", "34"},
				{"a lambda", "closure(", "co_yield by * i;", "co_yield by * i + 1;", "lambda", "8"},
				{"one with a static variable", "numbered()", "co_yield n;", "co_yield n + 1;", "order", "2"},
				{"one that throws", "fails(int)", "i++) co_yield i;", "i++) { Mark more; co_yield i; }", "", ""},
				{"one in the frame of another", "steps(int)", "co_yield shown(from + i);\n", "co_yield shown(from + i + 1);\n", "inside", "510"},
				{"one that another waits for", "leaf(int)", "co_return x + 1;", "co_return x + 2;", "sum", "17"},
				{"one that waits for others", "sum(", "co_return all +", "Mark more;\n\tco_return 2 * all +", "sum", "31"},
			} {
				said := a.edit("main.cpp", c.old, c.new)
				a.patched(said, "*")
				if !strings.Contains(said, "hcc ! coroutines that began before go on in their old code until they end: ") || !strings.Contains(said, c.begun) {
					t.Errorf("%s: %s", c.name, said)
				}
				if c.key != "" {
					want[c.key] = c.value
				}
				check(c.name)
				if l == "-O0" || c.begun != "leaf(int)" {
					all = append([]string{c.new, c.old}, all...)
				}
			}
			more := a.next().num("tick") + 120
			a.poll("the last ones of the old code to end", func() bool { return a.next().num("tick") > more })
			check("later")

			if said := a.edit("main.cpp", "int v = 0;\n\t\tGen", "int v = 0, w = 0;\n\t\tGen"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of ") {
				t.Errorf("another promise type: %s", said)
			}
			a.edit("main.cpp", "int v = 0, w = 0;", "int v = 0;")
			// Optimised code of sum may be fitted to leaf.
			if said := a.edit("main.cpp", "co_return x + 2;", "co_return x + 3;"); l == "-O0" {
				a.patched(said, "leaf(int)")
			} else if !strings.Contains(said, "not patched") || !strings.Contains(said, "a coroutine that began in the old code of sum(") {
				t.Errorf("a function that old code calls: %s", said)
			}
			a.edit("main.cpp", "co_return x + 3;", "co_return x + 2;")
			if l != "-O0" {
				a.notSwitched("deoptimize", "main.cpp", "is a coroutine")
			}
			check("refused ones")

			a.patched(a.edit("main.cpp", all...), "*")
			maps.Copy(want, state{"new": "2000", "member": "19", "lambda": "7", "inside": "500", "sum": "13", "order": "1"})
			if l != "-O0" {
				want["sum"] = "17"
			}
			check("all undone")

			a.patched(a.edit("main.cpp", "i++) co_yield shown(from + i);", "i++) co_yield shown(from + i + 5);", "co_yield by * i;", "co_yield by * i + 1;"), "*")
			want["new"], want["lambda"] = "2005", "8"
			check("two at once")
			want["pid"] = a.restartAlong(a.next())["pid"]
			want["old"], want["olds"] = "1005", "21"
			check("after a restart")
		})
	}
}

// No other code can go on with a coroutine, so a loop in one isn't moved.
func TestCoroutineLoop(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "endless", func(string) []string { return []string{"-std=c++20", "-g", "-O0", "-pthread"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "step", "1", "bad", "0")
	said := a.edit("main.cpp", "step = by;", "step = by + 6;")
	a.patched(said, "run()")
	if !strings.Contains(said, "until they end: run()") {
		t.Errorf("no warning: %s", said)
	}
	time.Sleep(4 * time.Second)
	a.want(a.next(), "step", "1", "bad", "0")
	if notes := strings.Join(a.snapshot(&a.notes), "\n"); !strings.Contains(notes, "still running its old code: run() (it is a coroutine)") || strings.Contains(notes, "moved the running") {
		t.Errorf("%s", notes)
	}
}

// One that crashed doesn't get the corrected code.
func TestCoroutineCrash(t *testing.T) {
	t.Parallel()
	const src = `#include <coroutine>
#include <cstdio>
#include <unistd.h>

struct Gen {
	struct promise_type {
		int v = 0;
		Gen get_return_object() { return {std::coroutine_handle<promise_type>::from_promise(*this)}; }
		std::suspend_always initial_suspend() noexcept { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) { v = x; return {}; }
		void return_void() {}
		void unhandled_exception() {}
	};
	std::coroutine_handle<promise_type> h;
};

static int none, *at;
static void sets() { at = &none; }
static int *find() { return &none; }
static int reach(int n) { return n + *find(); }

static Gen count(int from) {
	for (int i = from;; i++) {
		co_yield reach(i) + *at;
	}
}

static int step(Gen g) {
	g.h.resume();
	return g.h.promise().v;
}

int main() {
	Gen old = count(0);
	for (int tick = 0; tick < 1000000; tick++) {
		sets();
		Gen now = count(1000);
		int first = step(old);
		printf("tick=%d old=%d new=%d pid=%d\n", tick, first - tick, step(now), (int)getpid());
		fflush(stdout);
		now.h.destroy();
		usleep(5000);
	}
}
`
	a := buildFiles(t, map[string]string{"main.cpp": src}, func(string) []string { return []string{"-std=c++20", "-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.next()
	const why = `it can't go on with the new code, a restart is needed: type hcc restart\n +count\(int\) is a coroutine that goes on in its old code`
	a.matches(a.crashes("at = &none;", "at = nullptr;"), `in count\(.*, called by step\(Gen\)`)
	a.matches(a.saves("the program still waits", "main.cpp", "+ *at;", "+ (at ? *at : 0);"), `until they end: count\(int\)`, why)
	a.matches(a.saves("the program still waits", "main.cpp", "+ (at ? *at : 0);", "+ *at;", "at = nullptr;", "at = &none;", "g.h.resume();", "usleep(1);\n\tg.h.resume();"), why)
	a.restart()
	first := a.next()
	a.want(first, "old", "0", "new", "1000")

	// What it calls can still be corrected.
	a.patched(a.edit("main.cpp", "+ *at;", "+ *at + 1;"), "count(int)")
	a.crashes("return &none;", "return nullptr;")
	a.matches(a.goesOn("return nullptr;", "return &none;"), `reach\(int\) runs again`)
	a.want(a.next(), "old", "0", "new", "1001", "pid", first["pid"])

	a.edit("main.cpp", "at = &none;", "at = nullptr;")
	a.waitLog("It can't go on: count(")
	if said := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(said, "was replaced while it ran") {
		t.Error(said)
	}
}

// Every file that includes an inline coroutine has its own functions for it, and
// the program has one that begins it.
func TestSharedCoroutines(t *testing.T) {
	t.Parallel()
	const header = `#include <atomic>
#include <coroutine>
#include <cstdio>
#include <deque>
#include <thread>
#include <unistd.h>
#include <utility>

extern std::atomic<int> bad;

struct Gen {
	struct promise_type {
		int v = 0;
		Gen get_return_object() { return Gen(std::coroutine_handle<promise_type>::from_promise(*this)); }
		std::suspend_always initial_suspend() noexcept { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) { v = x; return {}; }
		void return_void() {}
		void unhandled_exception() {}
	};
	std::coroutine_handle<promise_type> h;
	explicit Gen(std::coroutine_handle<promise_type> h) : h(h) {}
	Gen(Gen &&o) : h(std::exchange(o.h, {})) {}
	~Gen() { if (h) h.destroy(); }
	int next() { h.resume(); return h.promise().v; }
};

inline Gen shared(int from) {
	int self = from;
	for (int i = 1;; i++) {
		co_yield from + 1;
		bad += self != from || i < 1;
	}
}

template <class T> Gen made(T from) {
	for (T last = from;; last = from) {
		co_yield from * 2;
		bad += last != from;
	}
}

template <int N> __attribute__((noinline)) void step(std::deque<Gen> &all, std::atomic<int> &one, std::atomic<int> &two) {
	all.push_back(shared(N));
	one = all.back().next();
	all.push_back(made(N));
	two = all.back().next();
	for (Gen &g : all) g.next();
	if (all.size() > 200) {
		all.pop_front();
		all.pop_front();
	}
}

template <int N> void work(std::atomic<int> &one, std::atomic<int> &two) {
	std::deque<Gen> all;
	for (int i = 0;; i++) {
		step<N>(all, one, two);
		if (i % 10 == 0) usleep(100);
	}
}
`
	const other = `#include "gen.h"
static std::atomic<int> one, two;
void other() { std::thread([] { work<20>(one, two); }).detach(); }
int others() { return one * 1000 + two; }
`
	const main = `#include "gen.h"
std::atomic<int> bad;
static std::atomic<int> one, two;
void other();
int others();
int main() {
	std::thread([] { work<10>(one, two); }).detach();
	other();
	usleep(50000);
	for (int tick = 0; tick < 1000000; tick++) {
		usleep(5000);
		printf("tick=%d one=%d two=%d others=%d bad=%d pid=%d\n", tick, (int)one, (int)two, others(), (int)bad, (int)getpid());
		fflush(stdout);
	}
}
`
	for _, l := range []string{"-O0", "-O2"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"gen.h": header, "main.cpp": main, "other.cpp": other}, func(string) []string { return []string{"-std=c++20", "-g", l, "-pthread"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			a.want(first, "one", "11", "two", "20", "others", "21040")
			shared, made := "co_yield from + 1;", "co_yield from * 2;"
			for n := range 6 {
				is, now := shared, made
				if n%3 != 1 {
					is = fmt.Sprintf("co_yield from + %d;", n+2)
				}
				if n%3 != 0 {
					now = fmt.Sprintf("{ T by[%d] = {}; co_yield from * %d + by[0]; }", n+1, n+3)
				}
				said := a.edit("gen.h", shared, is, made, now)
				a.patched(said, "*")
				if !strings.Contains(said, "until they end: ") {
					t.Errorf("no warning: %s", said)
				}
				shared, made = is, now
				plus, times := 1, 2
				fmt.Sscanf(shared, "co_yield from + %d;", &plus)
				if _, by, ok := strings.Cut(made, "co_yield from * "); ok {
					fmt.Sscanf(by, "%d", &times)
				}
				time.Sleep(50 * time.Millisecond)
				a.want(a.next(), "one", itoa(10+plus), "two", itoa(10*times), "others", itoa((20+plus)*1000+20*times), "bad", "0", "pid", first["pid"])
			}
		})
	}
}
