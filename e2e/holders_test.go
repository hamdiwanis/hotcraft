package e2e

import (
	"strings"
	"testing"
	"time"
)

// TestHolders changes constants that calls have pointers to. Those that end
// get the new ones soon. main, and what a thread was started for, never do.
func TestHolders(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"program", "signals", "library"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			var a *app
			if how == "library" {
				a = buildTargets(t, "holders", []string{"-Wno-register"},
					target{library("tables"), []string{"tables.cpp", "rows.c"}, []string{"-fPIC"}, nil},
					target{"app", []string{"main.cpp"}, nil, []string{"-ltables"}})
			} else {
				a = build(t, "holders")
			}
			if how == "signals" {
				a.env = append(a.env, "HOTCRAFT_PAUSE=signals")
			}
			a.start("", nil)
			pid := a.next()["pid"]
			for _, c := range []struct{ old, new, why string }{
				{"{3, 5}", "{3, 6}", "main keeps a pointer to levels, which changed"},
				{"{10, 20}", "{11, 20}", "main keeps a pointer to prices, which changed"},
				{`"one"`, `"two"`, "main keeps a pointer to title, which changed"},
				{"{1, 2}", "{1, 3}", "waving(void*) keeps a pointer to waves, which changed"},
				{"{12, 14}", "{12, 15}", "counting keeps a pointer to rows, which changed"},
				{"{4, 6}", "{4, 7}", "the program has stored a pointer to steps, which changed"},
				{"{50, 60}", "{50, 61}", "chosen points to choices, which changed"},
			} {
				if said := a.edit("tables.cpp", c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
					t.Errorf("want %q, got %q", c.why, said)
				}
				a.edit("tables.cpp", c.new, c.old)
			}
			a.want(a.next(), "level", "5", "cost", "10", "title", "one", "wave", "2", "step", "6", "row", "14", "choice", "60", "pid", pid)

			a.patched(a.edit("tables.cpp", "{30, 40}", "{30, 50}"), "bonus_list()")
			a.poll("the bonus", func() bool { return a.next()["bonus"] == "50" })
			time.Sleep(1500 * time.Millisecond)
			if n := a.snapshot(&a.notes); len(n) > 0 {
				t.Errorf("nothing uses old data, but: %q", n)
			}

			a.patched(a.edit("tables.cpp", "{7, 8}", "{7, 9}"), "lives_list()")
			a.poll("the hint about live()", func() bool { return len(a.snapshot(&a.notes)) > 0 })
			if n := a.snapshot(&a.notes)[0]; !strings.Contains(n, "still using the old lives: live(int const*). It gets the new data when it is called again") {
				t.Errorf("hotcraft said %q", n)
			}
			a.want(a.next(), "lives", "8", "bonus", "50", "pid", pid)
		})
	}
}

// TestHoldersOptimised has the pointers only in registers.
func TestHoldersOptimised(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "holders", func(string) []string { return []string{"-g", "-O2"} })
	a.start("", nil)
	a.next()
	for _, c := range []struct{ old, new, name string }{
		{"{3, 5}", "{3, 6}", "levels"},
		{"{1, 2}", "{1, 3}", "waves"},
	} {
		if said := a.edit("tables.cpp", c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, "the program has stored a pointer to "+c.name+", which changed") {
			t.Errorf("%s: %q", c.name, said)
		}
		a.edit("tables.cpp", c.new, c.old)
	}
}

// TestHoldersMoved has a loop that goes on in its new code, at once or later,
// with a pointer that its caller got before.
func TestHoldersMoved(t *testing.T) {
	t.Parallel()
	for _, pause := range []string{"3000", "2500000"} {
		t.Run(pause, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"level.c": "extern const int limits[2];\nconst int limits[2] = {1, 2};\n",
				"main.c": `#include <stdio.h>
#include <unistd.h>
extern const int limits[2];
static void run(const int *held) {
	for (;;) {
		usleep(` + pause + `);
		printf("pid=%d held=%d limit=%d\n", (int)getpid(), held[1], limits[1]);
		fflush(stdout);
	}
}
static void begin(void) { run(limits); }
int main(void) { begin(); }
`,
			}
			a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
			a.start("", nil)
			pid := a.next()["pid"]
			a.patched(a.edit("level.c", "{1, 2}", "{1, 3}"), "begin", "run")
			a.poll("the hint about run()", func() bool {
				return strings.Contains(strings.Join(a.snapshot(&a.notes), "\n"), "still using the old limits: run. It gets the new data")
			})
			a.want(a.next(), "held", "2", "limit", "3", "pid", pid)
			a.edit("level.c", "{1, 3}", "{1, 3} ")
			if n := strings.Count(strings.Join(a.snapshot(&a.notes), "\n"), "still using"); n != 1 {
				t.Errorf("hotcraft said it %d times", n)
			}
		})
	}
}
