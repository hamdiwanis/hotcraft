package e2e

import (
	"path/filepath"
	"testing"
)

const exceptions = `#include <cstdio>
#include <cstring>
#include <exception>
#include <stdexcept>
#include <unistd.h>

static int *nowhere, bad = 1;

const char *now() {
	static char text[100];
	auto e = std::current_exception();
	if (!e) return "none";
	try {
		std::rethrow_exception(e);
	} catch (std::exception &x) {
		snprintf(text, sizeof text, "%s", x.what());
	}
	return text;
}

int thrown() {
	if (bad) throw std::runtime_error("thrown");
	return 1;
}

int forbidden() noexcept {
	if (bad) throw std::runtime_error("forbidden");
	return 2;
}

int again() {
	try {
		throw std::runtime_error("again");
	} catch (std::exception &) {
		if (bad) throw;
	}
	return 3;
}

int inside() {
	try {
		throw std::runtime_error("inside");
	} catch (std::exception &x) {
		return bad ? *nowhere : 4;
	}
}

int plain() {
	return bad ? *nowhere : 5;
}

int called(int (*f)()) {
	try {
		throw std::runtime_error("called");
	} catch (std::exception &x) {
		int got = f();
		return strcmp(now(), "called") || strcmp(x.what(), "called") ? -1 : got + 10;
	}
}

int main(int, char **argv) {
	int (*all[])() = {thrown, forbidden, again, inside, plain};
	const char *names[] = {"thrown", "forbidden", "again", "inside", "plain"};
	bool within = argv[3] && !strcmp(argv[3], "called");
	for (int tick = 1;; tick++) {
		int got = 0;
		for (int i = 0; i < 5; i++)
			if (!strcmp(names[i], argv[2]) && !access(argv[1], F_OK)) got = within ? called(all[i]) : all[i]();
		printf("tick=%d pid=%d got=%d now=%s flying=%d\n", tick, getpid(), got, now(), std::uncaught_exceptions());
		fflush(stdout);
		usleep(4000);
	}
}
`

// What was thrown before the crash isn't the current exception any more when
// the program goes on, but one that the calls that stay have caught still is.
func TestCrashException(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, within, got string }{
		{"thrown", "", "1"},
		{"forbidden", "", "2"},
		{"again", "", "3"},
		{"inside", "", "4"},
		{"thrown", "called", "11"},
		{"plain", "called", "15"},
		{"inside", "called", ""},
	} {
		t.Run(c.name+c.within, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": exceptions}, func(string) []string { return []string{"-g", "-O0"} })
			a.start("", nil, filepath.Join(a.dir, "begin"), c.name, c.within)
			before := a.next()
			a.touch("begin")
			a.waitLog("It waits")
			old, fixed := map[string]string{
				"thrown":    `if (bad) throw std::runtime_error("thrown");`,
				"forbidden": `if (bad) throw std::runtime_error("forbidden");`,
				"again":     `if (bad) throw;`,
				"inside":    `return bad ? *nowhere : 4;`,
				"plain":     `return bad ? *nowhere : 5;`,
			}[c.name], map[string]string{"inside": "return 4;", "plain": "return 5;"}[c.name]
			if c.got == "" {
				a.matches(a.saves("the program still waits", "main.cpp", old, fixed),
					`it can't go on with the new code, a restart is needed: type hcc restart\n +hcc can't tell which exceptions inside\(\) was handling`)
				return
			}
			a.matches(a.goesOn(old, fixed), c.name+`\(\) runs again`)
			a.want(a.next(), "pid", before["pid"], "got", c.got, "now", "none", "flying", "0")
		})
	}
}
