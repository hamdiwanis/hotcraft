package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestBehind changes the layout of a variable while something points to it.
// The variable gets new memory, so what the hooks can't set again would use
// the old one.
func TestBehind(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ mode, why, hooks string }{
		{"main", "main is running and has a pointer to hero", "0"},
		{"call", "called(Hero*) is running and has a pointer to hero", "0"},
		{"register", "in_register() is running and has a pointer to hero", "0"},
		{"array", "in_array() is running and has a pointer to hero", "0"},
		{"object", "in_object() is running and has a pointer to hero", "0"},
		{"thread", "watch(void*) is running and has a pointer to hero", "0"},
		{"static", "in_static()::kept still has a pointer to hero", "1"},
		{"global", "current still has a pointer to hero", "1"},
		{"heap", "the program has stored a pointer to hero", "1"},
		{"cleared", "", "1"},
		{"each", "", "1"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "behind", framesOptions(t, "-Wno-register"))
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, c.mode)
			first := a.next()
			grown := []string{"// NEW", "long hats[4] = {};"}
			if a.signals() {
				a.refused(a.edit("main.cpp", grown...), "the stacks of the threads can't be read")
				return
			}
			going := func(size int, hooks, failed string) {
				t.Helper()
				now := a.next()
				a.want(now, "pid", first["pid"], "x", itoa(first.num("x")+now.num("tick")-first.num("tick")), "lives", "3",
					"size", itoa(size), "hooks", hooks, "failed", failed, "name", "hero")
			}
			said := a.edit("main.cpp", grown...)
			if c.why != "" {
				a.refused(said, c.why+", which would get new memory")
				going(first.num("size"), c.hooks, c.hooks)
				return
			}
			a.patched(said, "*")
			going(first.num("size")+32, "1", "0")
			a.patched(a.edit("main.cpp", "long hats[4] = {};", "long hats[8] = {};"), "*")
			going(first.num("size")+64, "2", "0")
			if n := strings.Join(a.snapshot(&a.notes), "\n"); strings.Contains(n, "pointer") {
				t.Errorf("hotcraft said: %s", n)
			}
		})
	}
}

func TestBehindBuild(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"main", "global"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "behind", framesOptions(t, "-Wno-register"))
			a.startBuild(mode)
			first := a.next()
			from := len(a.snapshot(&a.log))
			a.edit("main.cpp", "// NEW", "long hats[4] = {};")
			a.waitLogFrom(from, "restarted")
			a.poll("the new layout", func() bool { return a.next()["size"] == itoa(first.num("size")+32) })
			if now := a.next(); now["pid"] == first["pid"] || now["hooks"] != "0" {
				t.Errorf("not a new program: %v", now)
			}
		})
	}
}

// TestBehindOptimised has the pointer only in a register of an optimised main,
// which doesn't know the type.
func TestBehindOptimised(t *testing.T) {
	t.Parallel()
	for _, keeps := range []bool{true, false} {
		t.Run(map[bool]string{true: "kept", false: "fetched"}[keeps], func(t *testing.T) {
			t.Parallel()
			main := "struct Hero;\nHero &get();\nvoid round(Hero &);\nvoid frame();\nint main() {\n\tfor (;;) frame(), round(get());\n}\n"
			if keeps {
				main = strings.NewReplacer("\tfor", "\tHero &h = get();\n\tfor", "round(get())", "round(h)").Replace(main)
			}
			options := framesOptions(t)
			a := buildFiles(t, map[string]string{"main.cpp": main, "hero.cpp": `#include "hotcraft.h"
#include <cstdio>
#include <new>
#include <unistd.h>
struct Hero {
	int lives = 3, x = 0;
};
HOTCRAFT_CARRIES(Hero);
static Hero hero;
static int x, tick;
Hero &get() { return hero; }
void frame() {
	hotcraft_frame();
	usleep(1000);
}
void round(Hero &h) {
	h.x++;
	printf("tick=%d pid=%d x=%d size=%d\n", ++tick, (int)getpid(), hero.x, (int)sizeof hero);
	fflush(stdout);
}
HOTCRAFT_BEFORE_PATCH(hero) { x = hero.x; }
HOTCRAFT_AFTER_PATCH(hero) {
	if (!patch->failed) new (&hero) Hero;
	hero.x = x;
}
`}, func(name string) []string {
				if name == "main.cpp" {
					return append(options(name), "-O2")
				}
				return options(name)
			})
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			said, size := a.edit("hero.cpp", "int lives = 3,", "long more = 0;\n\tint lives = 3,"), 16
			if a.signals() {
				a.refused(said, "the stacks of the threads can't be read")
				size = 8
			} else if keeps {
				a.refused(said, "a running function may have a pointer to hero")
				size = 8
			} else {
				a.patched(said, "*")
			}
			now := a.next()
			a.want(now, "pid", first["pid"], "x", now["tick"], "size", itoa(size))
		})
	}
}

// An optimised loop has a constant's address in a register while it's in a
// library function, which on arm64 puts nothing on the stack.
func TestBehindLibrary(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"text.c": "const char text[] = \"" + strings.Repeat("a", 200) + "\";\n",
		"main.c": "extern const char text[];\nvoid spin(const char *);\nint main(void) {\n\tspin(text);\n}\n",
		"spin.c": `#include <stdio.h>
#include <unistd.h>
unsigned long strlen(const char *);
void spin(const char *s) {
	for (int tick = 1;; tick++) {
		unsigned long total = 0;
		for (int i = 0; i < 100000; i++) total += strlen(s);
		printf("tick=%d pid=%d size=%lu\n", tick, (int)getpid(), total / 100000);
		fflush(stdout);
	}
}
`}, func(name string) []string {
		if name == "spin.c" {
			return []string{"-g", "-O2", "-fno-builtin"}
		}
		return []string{"-g", "-O0"}
	})
	a.start("off", nil)
	first := a.next()
	for range 5 {
		a.refused(a.edit("text.c", "aaaa\";", "aaaabbbb\";"), "text", "changed") // or the loop goes on with the old one
		a.edit("text.c", "aaaabbbb\";", "aaaa\";")
	}
	a.want(a.next(), "size", "200", "pid", first["pid"])
	a.ticks()
}
