package e2e

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const optionMain = `#include <stdio.h>
#include <unistd.h>
struct pair { char a; int b; };
int f(int x) { return x + K; }
int size(void) { return sizeof(struct pair); }
int other(void);
int main(void) {
	for (int tick = 1;; tick++) {
		printf("tick=%d f=%d other=%d size=%d pid=%d\n", tick, f(1000), other(), size(), (int)getpid());
		fflush(stdout);
		usleep(5000);
	}
}
`

func optionFiles(t *testing.T, options ...string) *app {
	return buildFiles(t, map[string]string{
		"main.c": optionMain, "other.c": "int other(void) { return 2000 + K; }\n",
		"opts.txt": "-DK=5 @more.txt\n", "more.txt": "-DMORE\n",
	}, func(name string) []string {
		if name == "" {
			return nil
		}
		return append([]string{"-g", "-O0"}, options...)
	})
}

func (a *app) options(name, text string) func() {
	return func() { a.save(filepath.Join(a.dir, name), text) }
}

// TestOptionFile has commands read options from a file that changes.
func TestOptionFile(t *testing.T) {
	t.Parallel()
	a := optionFiles(t, "@opts.txt")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	a.want(first, "f", "1005", "other", "2005")
	a.patched(a.hears(a.options("opts.txt", "-DK=77 @more.txt\n")), "f", "other")
	a.want(a.next(), "f", "1077", "other", "2077", "pid", first["pid"])
	a.patched(a.hears(a.options("opts.txt", "-DK=5 @more.txt\n")), "f", "other")
	a.want(a.next(), "f", "1005", "other", "2005")
	a.patched(a.hears(a.options("more.txt", "-UK -DK=6\n")), "f", "other")
	a.want(a.next(), "f", "1006", "other", "2006")

	os.WriteFile(filepath.Join(a.dir, "more.txt"), []byte("-DMORE\n"), 0o644)
	a.patched(a.edit("main.c", "x + K", "x + K + 10"), "f", "other")
	a.want(a.next(), "f", "1015", "other", "2005")

	// Some builds only have it while they run.
	a.quiet(func() {
		os.Remove(filepath.Join(a.dir, "opts.txt"))
		os.Remove(filepath.Join(a.dir, "more.txt"))
	})
	a.patched(a.edit("main.c", "x + K + 10", "x + K + 20"), "f")
	a.want(a.next(), "f", "1025", "other", "2005")
	a.quiet(func() { a.commands(func(db []command) []command { return db }) })
	a.patched(a.hears(func() { a.write("opts.txt", "-DK=8") }), "f", "other")
	a.want(a.next(), "f", "1028", "other", "2008")

	contains(t, a.hears(a.options("opts.txt", "-DK=8 -fpack-struct")), "the compiler options of 2 files changed: -fpack-struct", "built and started again")
	a.patched(a.edit("main.c", "x + K + 20", "x + K + 30"), "f")
	a.want(a.next(), "f", "1038", "size", "8", "pid", first["pid"])
}

// TestOptionFileAtStart changes it before hcc knows all files, together with a source.
func TestOptionFileAtStart(t *testing.T) {
	t.Parallel()
	a := optionFiles(t, "@opts.txt")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"))
	a.waitLog("watching")
	os.WriteFile(filepath.Join(a.dir, "opts.txt"), []byte("-DK=77"), 0o644)
	os.WriteFile(filepath.Join(a.dir, "main.c"), []byte(strings.Replace(optionMain, "x + K", "x + K + 10", 1)), 0o644)
	a.poll("both changes", func() bool { st := a.next(); return st["f"] == "1087" && st["other"] == "2077" })
	for _, l := range a.snapshot(&a.log) {
		if strings.Contains(l, "not patched") {
			t.Error(l)
		}
	}
}

// TestOptionFileRestart changes it right before a restart, without a build and with one
// that doesn't know the file.
func TestOptionFileRestart(t *testing.T) {
	t.Parallel()
	a := optionFiles(t, "@opts.txt")
	os.WriteFile(filepath.Join(a.dir, "Makefile"), []byte("app: main.o other.o\n\t$(CC) -rdynamic -o app main.o other.o\n%.o: %.c\n\t$(CC) -g -O0 @opts.txt -c $< -o $@\n"), 0o644)
	a.commands(func(db []command) []command {
		for i, c := range db {
			name := filepath.Base(c.File)
			db[i] = command{a.dir, c.File, []string{env("CC", "cc"), "-g", "-O0", "@opts.txt", "-c", name, "-o", strings.TrimSuffix(name, ".c") + ".o"}}
		}
		return db
	})
	os.Remove(filepath.Join(a.dir, "app"))
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "make -C '" + a.dir + "' CC='" + env("CC", "cc") + "'"})
	first := a.next()
	a.options("opts.txt", "-DK=77")()
	a.restart()
	second := a.next()
	a.want(second, "f", "1077", "other", "2077", "size", "8")

	from := len(a.snapshot(&a.log))
	a.options("opts.txt", "-DK=6 -fpack-struct")()
	a.waitLogFrom(from, "the compiler options of 2 files changed: ")
	a.waitLogFrom(from, "● restarted")
	third := a.next()
	a.want(third, "f", "1006", "other", "2006", "size", "5")
	if first["pid"] == second["pid"] || second["pid"] == third["pid"] {
		t.Errorf("still the old process: %v %v %v", first, second, third)
	}
	a.patched(a.edit("main.c", "x + K", "x + K + 10"), "f")
	a.want(a.next(), "f", "1016", "size", "5", "pid", third["pid"])
}

// TestOptionFileOfCompiler has one that only the compiler reads.
func TestOptionFileOfCompiler(t *testing.T) {
	t.Parallel()
	out, _ := exec.Command(env("CC", "cc"), "--version").Output()
	clang := strings.Contains(string(out), "clang")
	text, option := "*cc1:\n+ -DK=%\n\n", "-specs=opts.cfg"
	if clang {
		text, option = "-DK=% -g\n", "--config=./opts.cfg"
	}
	a := buildFiles(t, map[string]string{"main.c": optionMain, "other.c": "int other(void) { return 2000 + K; }\n", "opts.cfg": strings.Replace(text, "%", "5", 1)}, func(name string) []string {
		if name == "" {
			return nil
		}
		return []string{"-g", "-O0", option}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	a.want(first, "f", "1005")
	a.patched(a.edit("main.c", "x + K", "x + K + 10"), "f")
	change := a.options("opts.cfg", strings.Replace(text, "%", "77", 1))
	if clang {
		a.patched(a.hears(change), "f", "other")
		a.want(a.next(), "f", "1087", "other", "2077", "pid", first["pid"])
		return
	}
	contains(t, a.hears(change), "the compiler options of 2 files changed: opts.cfg", "built and started again")
	a.refused(a.edit("main.c", "x + K + 10", "x + K + 20"), "the compiler options of main.c changed: opts.cfg")
	a.want(a.next(), "f", "1015", "other", "2005", "pid", first["pid"])
}

// TestOptionFileRecorded has hcc learn the commands from the build.
func TestOptionFileRecorded(t *testing.T) {
	t.Parallel()
	for _, with := range []string{"library", "links"} {
		t.Run(with, func(t *testing.T) {
			t.Parallel()
			a := scratch(t, map[string]string{
				"main.c": optionMain, "other.c": "int other(void) { return 2000 + K; }\n", "opts.txt": "-DK=5 @more.txt\n", "more.txt": "-DMORE\n",
				"Makefile": "app: main.o other.o\n\t$(CC) -rdynamic -o $@ $^\n%.o: %.c\n\techo '-g -O0 -DNAME=$*' > tmp.rsp\n\t$(CC) @tmp.rsp @opts.txt -c $< -o $@\n\trm tmp.rsp\n",
			})
			a.cwd, a.env = a.dir, []string{"HOTCRAFT_RECORD_WITH=" + with, "XDG_CACHE_HOME=" + filepath.Join(t.TempDir(), "cache")}
			first := a.running("make CC='" + cmp.Or(os.Getenv("CC"), "cc") + "'")
			a.patched(a.edit("main.c", "x + K", "x + K + 10"), "f")
			a.want(a.next(), "f", "1015", "other", "2005", "pid", first["pid"])

			was := first
			for _, c := range [][4]string{{"opts.txt", "-DK=77 @more.txt\n", "1087", "2077"}, {"more.txt", "-UK -DK=6\n", "1016", "2006"}} {
				from := len(a.snapshot(&a.log))
				a.options(c[0], c[1])()
				a.waitLogFrom(from, "the compiler options of 2 files changed: "+c[0])
				a.waitLogFrom(from, "● restarted")
				now := a.next()
				a.want(now, "f", c[2], "other", c[3])
				if now["pid"] == was["pid"] {
					t.Errorf("still the old process: %v", now)
				}
				was = now
			}
			a.patched(a.edit("main.c", "x + K + 10", "x + K + 20"), "f")
			a.want(a.next(), "f", "1026", "pid", was["pid"])

			a.quiet(func() { os.Remove(filepath.Join(a.dir, "opts.txt")) })
			a.patched(a.edit("main.c", "x + K + 20", "x + K + 30"), "f")
			a.want(a.next(), "f", "1036", "pid", was["pid"])
		})
	}
}
