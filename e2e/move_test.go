package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const ballC = `#include <stdio.h>
#include <string.h>
#include <unistd.h>

typedef struct { float x, y; } Vector2;

static int frames;
static int closed(void) { return frames > 100000000; }
static void begin(void) { frames++; usleep(3000); }
static int points(int level) { return level * 2; }

int main(void) {
	const int width = 100000;
	Vector2 ball = {10, 20};
	int score = 0, lives = 3;
	long history[4] = {0};
	char title[16] = "ball";

	while (!closed()) {
		begin();
		ball.x += 2.0f;
		if (ball.x > width) {
			ball.x = 0;
		}
		score += 1;
		history[frames % 4] = score;
		ball.y += 1.0f;
		printf("tick=%d pid=%d x=%.0f y=%.0f score=%d lives=%d title=%s sum=%ld\n", frames, (int)getpid(), ball.x, ball.y, score, lives, title,
		       history[0] + history[1] + history[2] + history[3]);
		fflush(stdout);
	}
	printf("over=1 score=%d title=%s\n", score, title);
	fflush(stdout);
	return 7;
}
`

const boxCpp = `#include <cstdio>
#include <string>
#include <unistd.h>
#include <vector>

static int alive;
struct Box {
	std::string name;
	Box(std::string n) : name(n) { alive++; }
	~Box() { alive--; }
};
static std::string twice(const std::string &s) { return s + s; }

int main(int argc, char **argv) {
	Box box("box");
	std::vector<int> seen;
	int tick = 0;
	double speed = 0.5;
	while (tick < 1000000000) {
		usleep(3000);
		tick++;
		speed += 0.5;
		seen.push_back(tick);
		std::printf("tick=%d pid=%d speed=%.1f name=%s seen=%zu alive=%d\n", tick, (int)getpid(), speed, twice(box.name).c_str(), seen.size(), alive);
		std::fflush(stdout);
		for (int i = 0; i < 3; i++) {
			speed += 0.25;
		}
	}
	return argc;
}
`

func startSource(t *testing.T, file, source string, args ...string) *app {
	t.Helper()
	a := buildFiles(t, map[string]string{file: source}, func(string) []string { return []string{"-g", "-O0"} })
	for i, arg := range args {
		args[i] = strings.ReplaceAll(arg, "DIR", a.dir)
	}
	a.start("off", nil, args...)
	return a
}

// moves makes an edit that changes main, and checks that its loop goes on in
// the new code.
func (a *app) moves(file string, pairs ...string) {
	a.t.Helper()
	notes := len(a.snapshot(&a.notes))
	a.moved(a.edit(file, pairs...), notes)
}

func (a *app) moved(said string, notes int) {
	a.t.Helper()
	if a.patched(said, "main", "*"); strings.Contains(said, " to the new code · ") {
		return
	}
	// On a slow machine the word comes a little later.
	a.poll("the loop to move", func() bool { return len(a.snapshot(&a.notes)) > notes })
	if n := a.snapshot(&a.notes)[notes]; !strings.Contains(n, "moved the running loop of main") {
		a.t.Fatalf("not moved: %s", n)
	}
}

// rearranges reports whether hcc can move the variables of a running call.
func rearranges(t *testing.T) bool {
	t.Helper()
	return runtime.GOARCH != "arm64" || !clang(t)
}

// shifts makes an edit that may put main's variables elsewhere. With clang's code
// for arm64, hcc can refuse that: then the loop has to go on unharmed, and shifts
// takes the edit back.
func (a *app) shifts(file string, pairs ...string) bool {
	a.t.Helper()
	if rearranges(a.t) {
		a.moves(file, pairs...)
		return true
	}
	before, text, notes := a.next(), a.text(file), len(a.snapshot(&a.notes))
	said := a.edit(file, pairs...)
	if !strings.Contains(said, "main keeps its old code") {
		a.moved(said, notes)
		return true
	}
	if !strings.Contains(said, "its variables would be in other places") {
		a.t.Fatalf("hotcraft said %q", said)
	}
	a.want(a.next(), "pid", before["pid"])
	now := a.text(file)
	a.tryEdit(file, now, text)
	return false
}

// ticks checks that no round of the loop is missing or was run twice.
func (a *app) ticks() {
	a.t.Helper()
	last, pid := 0, ""
	lines := a.snapshot(&a.out)
	for _, line := range lines[:len(lines)-1] {
		st := parse(line)
		if st["tick"] == "" {
			continue
		}
		if last > 0 && (st.num("tick") != last+1 || st["pid"] != pid) {
			a.t.Fatalf("after tick %d of process %s: %s", last, pid, line)
		}
		last, pid = st.num("tick"), st["pid"]
	}
}

func TestLoopC(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.c", ballC)
	step := func(k string) int {
		one := a.next()
		two := a.next()
		return (two.num(k) - one.num(k)) / (two.num("tick") - one.num("tick"))
	}
	check := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
	// A constant, a call, a new statement, one less, and conditions.
	a.moves("main.c", "ball.x += 2.0f", "ball.x += 5.0f")
	check("x", step("x"), 5)
	a.moves("main.c", "score += 1", "score += points(8)")
	check("score", step("score"), 16)
	a.moves("main.c", "\t\tball.y += 1.0f;\n", "\t\tball.y += 1.0f;\n\t\tlives += 2;\n\t\tstrcpy(title, \"new\");\n")
	check("lives", step("lives"), 2)
	a.want(a.next(), "title", "new")
	a.moves("main.c", "\t\tball.y += 1.0f;\n", "")
	check("y", step("y"), 0)
	a.moves("main.c", "ball.x > width", "ball.x > 0 && score > 0")
	a.want(a.next(), "x", "0")
	a.moves("main.c", "!closed()", "!closed() && score != 3")
	check("lives", step("lives"), 2)
	each := 16
	if a.shifts("main.c", "\t\tscore += points(8);\n", "\t\tint bonus = frames % 5;\n\t\tlong more[2] = {bonus, 1};\n\t\tscore += points(8) - bonus + (int)more[0] - (int)more[1];\n") {
		each = 15
	}
	check("score", step("score"), each)
	a.moves("main.c", "points(8)", "points(9)")
	check("score", step("score"), each+2)
	a.ticks()

	// The code after the loop is the new one too, and it finds the caller.
	a.edit("main.c", "over=1", "over=2")
	a.tryEdit("main.c", "score != 3", "score < 3")
	a.poll("the program to leave the loop", func() bool {
		out := a.snapshot(&a.out)
		return strings.HasPrefix(out[len(out)-1], "over=")
	})
	out := a.snapshot(&a.out)
	if end := parse(out[len(out)-1]); end["over"] != "2" || end["title"] != "new" {
		t.Errorf("the end: %v", end)
	}
	if n := a.snapshot(&a.notes); strings.Contains(strings.Join(n, "\n"), "old code") {
		t.Errorf("hotcraft said %q", n)
	}
}

func TestLoopCpp(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.cpp", boxCpp)
	a.moves("main.cpp", "speed += 0.5", "speed = 1000 + tick")
	st := a.next()
	a.want(st, "speed", fmt.Sprintf("%d.0", 1000+st.num("tick")))
	a.moves("main.cpp", "i < 3", "i < 2")
	a.moves("main.cpp", "\t\tseen.push_back(tick);\n", "\t\tseen.push_back(tick);\n\t\tif (tick % 2) {\n\t\t\tseen.pop_back();\n\t\t}\n")
	// Objects that are made and destroyed in each round.
	last := "\t\tspeed = 1000 + tick;\n"
	if a.shifts("main.cpp", last, "\t\tBox extra(twice(\"abc\"));\n\t\tspeed = 2000 + (int)extra.name.size();\n") {
		a.want(a.next(), "alive", "2", "speed", "2006.0", "name", "boxbox")
		a.moves("main.cpp", "2000 + (int)", "3000 + (int)")
		a.want(a.next(), "alive", "2", "speed", "3006.0")
		last = "\t\tBox extra(twice(\"abc\"));\n\t\tspeed = 3000 + (int)extra.name.size();\n"
	}
	a.moves("main.cpp", last, "\t\tspeed = 4;\n")
	a.want(a.next(), "alive", "1", "speed", "4.0", "name", "boxbox")
	a.ticks()
	if n := a.snapshot(&a.notes); strings.Contains(strings.Join(n, "\n"), "old code") {
		t.Errorf("hotcraft said %q", n)
	}
}

// Objects in a loop that ends with break: gcc puts the code that destroys them
// behind the function's end.
func TestLoopObjects(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.cpp", `#include <cstdio>
#include <string>
#include <unistd.h>
static int over, rounds;
int main(int argc, char **) {
	int tick = 0;
	std::string name(argc, 'x');
	size_t size = 0;
	for (;;) {
		rounds++; // a long instruction, for signals
		tick++;
		if (over) break;
		usleep(3000);
		std::printf("tick=%d size=%zu pid=%d name=%s\n", tick, size, (int)getpid(), name.c_str());
		std::fflush(stdout);
	}
	return 0;
}
`)
	pid := a.next()["pid"]
	a.moves("main.cpp", "\t\tusleep(3000);\n", "\t\tusleep(3000);\n\t\tstd::string s = std::to_string(tick + 1000000);\n\t\tsize = s.size();\n")
	a.want(a.next(), "size", "7")
	size := "7"
	if a.shifts("main.cpp", "size = s.size()", "size = tick ? (s + std::to_string(12345)).size() : 1") {
		size = "12"
	}
	a.want(a.next(), "size", size, "pid", pid, "name", "x")
	a.moves("main.cpp", "tick + 1000000", "tick + 10000000")
	a.want(a.next(), "size", map[string]string{"7": "8", "12": "13"}[size], "pid", pid, "name", "x")
	a.ticks()
}

// Where the new code can't take over, the old one goes on unharmed.
func TestLoopStays(t *testing.T) {
	cases := []struct {
		name, old, new, why string
		first               []string // edits of the program before it starts
	}{
		{name: "before", old: "lives = 3", new: "lives = 4", why: "line 15 changed, and its loop doesn't come back there"},
		{name: "type", old: "int score = 0, lives = 3;", new: "int lives = 3; long score = 0;", why: "changed"},
		{name: "size", old: "history[4] = {0}", new: "history[5] = {0}", why: "changed"},
		{name: "moved", old: "\twhile (!closed()) {\n", new: "\tlives++;\n\twhile (!closed()) {\n", why: "changed, and its loop doesn't come back there"},
		{name: "left", old: "score += 1", new: "score += 2", why: "it has left its loop",
			first: []string{"while (!closed())", "for (int i = 0; !closed() && i < 3; i++)", "\tprintf(\"over", "\tforever();\n\tprintf(\"over", "int main", `static void forever(void) {
	for (;;) {
		begin();
		printf("tick=%d pid=%d score=%d lives=3 title=ball\n", frames, (int)getpid(), frames);
		fflush(stdout);
	}
}

int main`}},
		{name: "alloca", old: "score += 1", new: "score += 2", why: "alloca",
			first: []string{"\t\tbegin();\n", "\t\tbegin();\n\t\tchar room[frames % 8 + 1];\n\t\troom[0] = 1;\n\t\tscore += room[0] - 1;\n"}},
		{name: "setjmp", old: "score += 1", new: "score += 2", why: "setjmp",
			first: []string{"#include <string.h>\n", "#include <string.h>\n#include <setjmp.h>\n", "\t\tbegin();\n", "\t\tbegin();\n\t\tstatic jmp_buf env;\n\t\tif (setjmp(env)) score = 0;\n"}},
		{name: "setjmp removed", old: "\t\tif (setjmp(env)) score = 0;\n", new: "", why: "setjmp",
			first: []string{"#include <string.h>\n", "#include <string.h>\n#include <setjmp.h>\n", "\t\tbegin();\n", "\t\tbegin();\n\t\tstatic jmp_buf env;\n\t\tif (setjmp(env)) score = 0;\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if !rearranges(t) && c.name == "size" {
				c.why = "its variables would be in other places"
			}
			a := startSource(t, "main.c", strings.NewReplacer(c.first...).Replace(ballC))
			said := a.edit("main.c", c.old, c.new)
			if strings.Contains(said, "patched") || !strings.Contains(said, "main keeps its old code") || !strings.Contains(said, c.why) {
				t.Errorf("hotcraft said %q, not %q", said, c.why)
			}
			time.Sleep(300 * time.Millisecond)
			st := a.next()
			a.want(st, "score", st["tick"], "lives", "3", "title", "ball")
			a.ticks()
		})
	}
}

// A program that was started with the changes has its loop from an object file.
func TestLoopRestart(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "startup")
	a.moves("main.cpp", `"tick=%d word`, `"tock=%d word`)
	first := a.next()
	a.restart()
	a.poll("the new process, with the new loop", func() bool {
		st := a.next()
		return st["tock"] != "" && st.num("tock") < first.num("tock")
	})
	a.moves("main.cpp", `"tock=%d word`, `"tack=%d word`)
	a.poll("the next one", func() bool { return a.next()["tack"] != "" })
}

// The old code may have changed the arguments of a call that moved, and a crash
// hides the call from a look at the stacks.
func TestLoopCrash(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.c", `#include <stdio.h>
#include <unistd.h>

static int half(int n) { return n / 2; }

static void play(int from) {
	int tick = 0;
	for (;;) {
		usleep(3000);
		tick++;
		from++;
		printf("tick=%d pid=%d from=%d half=%d\n", tick, (int)getpid(), from, half(tick));
		fflush(stdout);
	}
}

int main(void) {
	for (;;) play(100);
}
`)
	before := a.next()
	a.saves("It waits", "main.c", "n / 2", null+" n / 2")
	a.matches(a.saves("the program goes on", "main.c", null+" n / 2", "n / 2", "half=%d", "Half=%d"), `half runs again`)
	a.poll("the new loop", func() bool { return a.next()["Half"] != "" })
	after := a.next()
	a.want(after, "pid", before["pid"])
	if n := after.num("from") - after.num("tick"); n != 100 {
		t.Errorf("a new call: %v", after)
	}

	a.patched(a.edit("main.c", "from++;", "tick += 0;"), "play")
	a.poll("the loop to move", func() bool { return a.next()["from"] == a.next()["from"] })
	a.saves("It waits", "main.c", "tick += 0;", "tick += 0; "+null)
	a.matches(a.saves("the program goes on", "main.c", " "+null, ""), `left play without running it again`)
	a.want(a.next(), "pid", before["pid"], "from", "100")
}

// Each thread moves for itself, and so does each call of a recursive function.
func TestLoopThreads(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.cpp", `#include <atomic>
#include <cstdio>
#include <thread>
#include <unistd.h>

static std::atomic<int> step[6];
static std::atomic<long> sum[6];

static void worker(int id) {
	long mine = id;
	for (;;) {
		usleep(1000);
		mine += 10;
		sum[id] = mine;
		step[id] = 1;
	}
}

static int walk(int depth) {
	int mine = depth * 100;
	for (int i = 0; i < 1000000000; i++) {
		usleep(1000);
		mine += 10;
		if (depth < 2) {
			mine += walk(depth + 1) & 0;
		} else if (i == 2) {
			return mine;
		}
		sum[4 + depth % 2] = mine;
		step[4 + depth % 2] = 1;
	}
	return 0;
}

int main() {
	std::thread threads[] = {std::thread(worker, 0), std::thread(worker, 1), std::thread(worker, 2), std::thread(worker, 3), std::thread(walk, 0)};
	for (int tick = 1;; tick++) {
		std::printf("tick=%d pid=%d steps=%d%d%d%d%d%d rest=%ld%ld%ld%ld\n", tick, (int)getpid(), +step[0], +step[1], +step[2], +step[3], +step[4], +step[5],
			    sum[0] % 10, sum[1] % 10, sum[2] % 10, sum[3] % 10);
		std::fflush(stdout);
		usleep(3000);
	}
}
`)
	for v := 2; v < 5; v++ {
		var pairs []string
		for _, of := range []string{"step[id]", "step[4 + depth % 2]"} {
			pairs = append(pairs, fmt.Sprintf("%s = %d;", of, v-1), fmt.Sprintf("%s = %d;", of, v))
		}
		a.patched(a.edit("main.cpp", pairs...), "*")
		want := strings.Repeat(strconv.Itoa(v), 6)
		a.poll("all loops to move", func() bool { return a.next()["steps"] == want })
		a.want(a.next(), "rest", "0123")
	}
	a.ticks()
}

// A thread that missed two saves gets into the code between them. No jump may
// cover the place where it does.
func TestLoopTwoBehind(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": `#include <pthread.h>
#include <stdio.h>
#include <unistd.h>
static int retry;
static void tick(int id) { (void)id; }
static void rest(int id) {
	while (id == 1 && access("hold", F_OK) == 0) usleep(1000);
	usleep(2000);
}
static void loop(int id) {
	int i = 0;
	for (;;) {
		i++;
		do {
			tick(id);
		} while (retry);
		rest(id);
		printf("tick=%d id=%d v=1 pid=%d\n", i, id, (int)getpid());
		fflush(stdout);
	}
}
static void *second(void *x) { loop(1); return x; }
int main(int argc, char **argv) {
	pthread_t t;
	if (chdir(argv[argc - 1])) return 1;
	pthread_create(&t, 0, second, 0);
	loop(0);
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	hold := filepath.Join(a.dir, "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a.start("", nil, a.dir)
	pid := a.next()["pid"]
	a.patched(a.edit("main.c", "\t\tdo {\n\t\t\ttick(id);\n\t\t} while (retry);\n", "\t\ttick(id);\n"), "*")
	a.patched(a.edit("main.c", "v=1", "v=2"), "*")
	stays := false
	a.poll("the first thread to move", func() bool {
		// With signals, only an instruction that is long enough can make place for a jump.
		stays = a.signals() && strings.Contains(strings.Join(a.snapshot(&a.notes), "\n"), "still running its old code: loop (a thread may be where the jump has to go). It gets the new code when it is called again")
		return stays || a.next()["v"] == "2"
	})
	os.Remove(hold)
	v := "2"
	if stays {
		v = "1"
	}
	a.poll("the second thread to move", func() bool { s := a.next(); return s["id"] == "1" && s["v"] == v })
	a.want(a.next(), "pid", pid)
}

// Each save that puts the variables elsewhere needs a further piece of the
// stack, and this one is small.
func TestLoopSmallStack(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": `#include <pthread.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
#ifdef __aarch64__
#define STACK 131072 /* the least there */
#else
#define STACK 65536
#endif
static void *work(void *x) {
	char buffer[STACK / 8];
	int i = 0;
	memset(buffer, 0, sizeof buffer);
	for (;;) {
		i++;
		printf("tick=%d v=0 pid=%d\n", i + buffer[i % sizeof buffer], (int)getpid());
		fflush(stdout);
		usleep(2000);
	}
	return x;
}
int main(void) {
	pthread_t t;
	pthread_attr_t a;
	pthread_attr_init(&a);
	if (pthread_attr_setstacksize(&a, STACK)) return 1;
	pthread_create(&t, &a, work, 0);
	pthread_join(t, 0);
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("", nil)
	pid := a.next()["pid"]
	refused := 0
	for v := 1; v < 10; v++ {
		from := len(a.snapshot(&a.log))
		notes := len(a.snapshot(&a.notes))
		said := a.edit("main.c", "\t\ti++;", fmt.Sprintf("\t\ti++; long v%d = i; (void)v%[1]d;", v), fmt.Sprintf("v=%d ", v-1), fmt.Sprintf("v=%d ", v))
		if strings.Contains(said, "moved") {
			a.poll("the new code", func() bool { return a.next()["v"] == strconv.Itoa(v) })
			continue
		}
		a.poll("a word about the old code", func() bool { return len(a.snapshot(&a.notes)) > notes })
		if note := a.snapshot(&a.notes)[notes]; !strings.Contains(note, "too large for the stack of its thread") && (rearranges(t) || !strings.Contains(note, "its variables would be in other places")) {
			t.Fatalf("hotcraft said %q", strings.Join(append(a.snapshot(&a.log)[from:], note), "\n"))
		}
		refused++
	}
	if rearranges(t) && refused == 0 {
		t.Error("every save got a piece of the stack")
	}
	a.want(a.next(), "pid", pid)
	a.ticks()
}

// A loop that waits in a call moves once that returns, or once an inner loop
// that can't move ends.
func TestLoopWaits(t *testing.T) {
	const rest = `while (access(until, F_OK) != 0) {
		printf("resting=1\n");
		fflush(stdout);
		usleep(5000);
	}
`
	for _, c := range []struct{ name, rest, hint string }{
		{"in a call", "rest(until);", "main goes on in the new code when its loop begins again"},
		{"in a loop", rest, "still running its old code: main (line 19 changed, and its loop doesn't come back there). It gets the new code when it leaves that loop"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOARCH == "arm64" && clang(t) { // it shares the 1 of tick++
				c.hint = strings.Replace(c.hint, "line 19", "line 18", 1)
			}
			a := startSource(t, "main.c", `#include <stdio.h>
#include <unistd.h>

static void rest(const char *until) {
	`+rest+`}

int main(int argc, char **argv) {
	const char *until = argv[1];
	int tick = 0;
	int v = 0;
	for (;;) {
		usleep(5000);
		tick++;
		v = 1;
		if (tick == 5) {
			`+c.rest+`
		}
		printf("tick=%d pid=%d v=%d\n", tick, (int)getpid(), v);
		fflush(stdout);
	}
}
`, "DIR/go")
			a.poll("the program to rest", func() bool { return a.next()["resting"] == "1" })
			a.patched(a.edit("main.c", "v = 1", "v = 2"), "main")
			a.poll("the hint", func() bool { return len(a.snapshot(&a.notes)) > 0 })
			if n := a.snapshot(&a.notes)[0]; !strings.Contains(n, c.hint) {
				t.Errorf("hotcraft said %q", n)
			}
			if err := os.WriteFile(filepath.Join(a.dir, "go"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			a.poll("the new code", func() bool { return a.next()["v"] == "2" })
			a.poll("the word that it moved", func() bool {
				return strings.Contains(strings.Join(a.snapshot(&a.notes), "\n"), "moved the running loop of main to the new code")
			})
			a.ticks()
		})
	}
}

// counting is a loop that notices if its variable isn't where it was.
const counting = `	for (;;) {
		int left = 1000;
		while (left--) {
			state = left == 999 - spins++ % 1000 ? 1 : -1;
			usleep(1000);
		}
	}
`

// inTime checks that the running loop moved at once. With signals, the inner loop
// has no instruction that is long enough for a jump, so it may have to end first.
func (a *app) inTime() {
	a.t.Helper()
	signals := strings.Contains(strings.Join(a.snapshot(&a.log), "\n"), "hcc · pausing threads with signals")
	for i, n := range a.snapshot(&a.notes) {
		if !strings.Contains(n, "old code") {
			continue
		}
		if !signals || !strings.Contains(n, "(a thread may be where the jump has to go). It gets the new code when it leaves that loop") {
			a.t.Errorf("hotcraft said %q", n)
			continue
		}
		a.poll("the word that it moved", func() bool {
			return strings.Contains(strings.Join(a.snapshot(&a.notes)[i:], "\n"), "moved the running loop of ")
		})
	}
}

// stays is what grows checks with clang's code for arm64: the array would move the
// variable, so the loop goes on in its old code until that edit is taken back.
func (a *app) stays(file, key, pid string) {
	a.t.Helper()
	a.edit(file, "% 1000 ? 1 : -1;", "% 1000 ? 2 : -1;")
	a.see(key, "2")
	a.inTime()
	notes := len(a.snapshot(&a.notes))
	a.edit(file, "\t\tint left = 1000;\n", "\t\tint more[40];\n\t\tint left = 1000;\n", "\t\t\tstate = left", "\t\t\tmore[1] = 3;\n\t\t\tstate = left", "? 2 : -1;", "? more[1] : -1;")
	a.poll("a word about the old code", func() bool { return len(a.snapshot(&a.notes)) > notes })
	if n := a.snapshot(&a.notes)[notes]; !strings.Contains(n, "its variables would be in other places") {
		a.t.Errorf("hotcraft said %q", n)
	}
	a.want(a.next(), key, "2", "pid", pid)
	a.edit(file, "\t\tint more[40];\n", "", "\t\t\tmore[1] = 3;\n", "", "? more[1] : -1;", "? 4 : -1;")
	a.want(a.see(key, "4"), "pid", pid)
	for _, line := range a.snapshot(&a.out) {
		if st := parse(line); st[key] == "-1" {
			a.t.Fatalf("the loop lost its variable: %s", line)
		}
	}
	a.ticks()
}

// grows gives the loop an array before that variable, and then another value.
func (a *app) grows(file, key string) {
	a.t.Helper()
	pid := a.see(key, "1")["pid"]
	if !rearranges(a.t) {
		a.stays(file, key, pid)
		return
	}
	a.edit(file, "\t\tint left = 1000;\n", "\t\tint more[40];\n\t\tint left = 1000;\n",
		"\t\t\tstate = left == 999 - spins++ % 1000 ? 1 : -1;\n", "\t\t\tmore[1] = 2;\n\t\t\tstate = left == 999 - spins++ % 1000 ? more[1] : -1;\n")
	a.see(key, "2")
	a.inTime()
	a.edit(file, "more[1] = 2;", "more[1] = 3;")
	a.see(key, "3")
	a.inTime()
	a.edit(file, "more[1] = 3;", "more[1] = 2;") // an undo
	a.want(a.see(key, "2"), "pid", pid)
	for _, line := range a.snapshot(&a.out) {
		if st := parse(line); st[key] == "-1" {
			a.t.Fatalf("the loop lost its variable: %s", line)
		}
	}
	a.inTime()
	a.ticks()
}

// The loop is in a lambda, and a new one before it takes its number.
func TestLoopInLambda(t *testing.T) {
	t.Parallel()
	a := startSource(t, "main.cpp", `#include <cstdio>
#include <thread>
#include <unistd.h>

static int state, spins;

static void begin() {
	std::thread([] {
`+counting+`	}).detach();
}

int main() {
	begin();
	for (int tick = 1; tick < 1000000; tick++) {
		usleep(3000);
		std::printf("tick=%d pid=%d state=%d\n", tick, (int)getpid(), state);
		std::fflush(stdout);
	}
}
`)
	a.patched(a.edit("main.cpp", "\tstd::thread([] {\n", "\t[] { spins++; }();\n\tstd::thread([] {\n"), "begin()", "*")
	a.grows("main.cpp", "state")
}

func TestLoopInLibrary(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "#include <stdexcept>\n", "#include <stdexcept>\n#include <unistd.h>\n\nint state, spins;\n\nvoid engine_spin() {\n"+counting+"}\n")
	a.rewrite("main.cpp", "int extra() { return 0; }", "extern int state;\nvoid engine_spin();\nint extra() { return state; }")
	a.rewrite("main.cpp", "\tint pressed = 0;", "\tstd::thread(engine_spin).detach();\n\tint pressed = 0;")
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.grows("engine.cpp", "extra")
}
