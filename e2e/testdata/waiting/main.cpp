#include <coroutine>
#include <cstdio>
#include <deque>
#include <memory>
#include <string>
#include <unistd.h>
#include <utility>

#define KEEP __attribute__((noinline))

static int bad, live;

// It notices if code finds it in another place than the code that made it.
struct Mark {
	const void *self = this;
	Mark() { live++; }
	Mark(const Mark &) { live++; }
	~Mark() { bad += self != this; live--; }
};

struct Gen {
	struct promise_type {
		int v = 0;
		Gen get_return_object() { return Gen(std::coroutine_handle<promise_type>::from_promise(*this)); }
		std::suspend_always initial_suspend() noexcept { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) { v = x; return {}; }
		void return_void() {}
		void unhandled_exception() { throw; }
	};
	std::coroutine_handle<promise_type> h;
	explicit Gen(std::coroutine_handle<promise_type> h) : h(h) {}
	Gen(Gen &&o) : h(std::exchange(o.h, {})) {}
	~Gen() { if (h) h.destroy(); }
	int next() { h.resume(); return h.promise().v; }
};

struct Task {
	struct promise_type {
		std::coroutine_handle<> then;
		int v = 0;
		struct Last {
			bool await_ready() noexcept { return false; }
			std::coroutine_handle<> await_suspend(std::coroutine_handle<promise_type> h) noexcept {
				return h.promise().then ? h.promise().then : std::noop_coroutine();
			}
			void await_resume() noexcept {}
		};
		Task get_return_object() { return Task(std::coroutine_handle<promise_type>::from_promise(*this)); }
		std::suspend_always initial_suspend() noexcept { return {}; }
		Last final_suspend() noexcept { return {}; }
		void return_value(int x) { v = x; }
		void unhandled_exception() { throw; }
	};
	std::coroutine_handle<promise_type> h;
	explicit Task(std::coroutine_handle<promise_type> h) : h(h) {}
	Task(Task &&o) : h(std::exchange(o.h, {})) {}
	~Task() { if (h) h.destroy(); }
	bool await_ready() { return false; }
	std::coroutine_handle<> await_suspend(std::coroutine_handle<> c) { h.promise().then = c; return h; }
	int await_resume() { return h.promise().v; }
};

static std::deque<std::coroutine_handle<>> naps;
struct Nap {
	bool await_ready() { return false; }
	void await_suspend(std::coroutine_handle<> h) { naps.push_back(h); }
	void await_resume() {}
};

KEEP static int shown(int x) { return x; }

KEEP Gen count(int from) {
	Mark m;
	for (int i = 0;; i++) co_yield shown(from + i);
}

struct Scale {
	int by;
	KEEP Gen times(std::string text, std::unique_ptr<int> n, Mark m) {
		for (;;) co_yield by * *n + (int)text.size();
	}
};

KEEP Gen closure(int by) {
	static auto f = [](int by) -> Gen {
		Mark m;
		for (int i = 1;; i++) co_yield by * i;
	};
	return f(by);
}

KEEP Gen fails(int rounds) {
	Mark m;
	for (int i = 0; i < rounds; i++) co_yield i;
	throw rounds;
}

// An optimising compiler can put the frame of steps into the one of inside.
static Gen steps(int from) {
	Mark m;
	for (int i = 0;; i++) {
		co_yield shown(from + i);
		co_yield shown(from - i);
	}
}

KEEP Gen inside(int from) {
	Gen in = steps(from);
	for (;;) co_yield in.next() * 10;
}

KEEP Task leaf(int x) {
	Mark m;
	co_await Nap{};
	co_return x + 1;
}

KEEP Task sum(std::string name, int n) {
	Mark m;
	int all = 0;
	for (int i = 0; i < n; i++) all += co_await leaf(i);
	co_return all + (int)name.size();
}

KEEP Gen numbered() {
	static int n;
	n++;
	co_yield n;
}

template <class F> KEEP static int first(F begin) {
	Gen g = begin();
	return g.next();
}

int main() {
	Scale scale{3};
	Gen old = count(1000), member = scale.times("four", std::make_unique<int>(5), {}), lambda = closure(1), deep = inside(50);
	std::deque<Gen> failing, kept;
	std::deque<Task> tasks;
	int caught = 0, last = 0;
	for (int tick = 0; tick < 1000000; tick++) {
		failing.push_back(fails(100));
		for (Gen &g : failing) {
			try {
				g.next();
			} catch (int) {
				caught++;
			}
		}
		if (failing.front().h.done()) {
			failing.front().h = {}; // some versions of clang would destroy its variables twice
			failing.pop_front();
		}
		kept.push_back(count(0));
		kept.back().next();
		if (kept.size() > 50) kept.pop_front();
		for (std::deque<std::coroutine_handle<>> now = std::exchange(naps, {}); !now.empty(); now.pop_front()) now.front().resume();
		tasks.push_back(sum("abc", 4));
		tasks.back().h.resume();
		while (tasks.front().h.done()) {
			last = tasks.front().h.promise().v;
			tasks.pop_front();
		}
		printf("tick=%d old=%d new=%d member=%d lambda=%d inside=%d deep=%d sum=%d caught=%d waiting=%d live=%d bad=%d olds=%d order=%d pid=%d\n", tick, old.next() - tick,
			first([] { return count(2000); }), first([&] { return scale.times("four", std::make_unique<int>(5), {}); }), first([] { return closure(7); }),
			first([] { return inside(50); }), deep.next(), last, caught, (int)failing.size(), live, bad, member.next() + lambda.next() - tick, first(numbered) - tick, (int)getpid());
		fflush(stdout);
		usleep(5000);
	}
}
