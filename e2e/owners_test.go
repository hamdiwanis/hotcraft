package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// lists saves files at once, and deletes those without text. The list of commands has what is there.
func (a *app) lists(files map[string]string) string {
	a.t.Helper()
	return a.hears(func() {
		a.cmd.Process.Signal(syscall.SIGSTOP)
		defer a.cmd.Process.Signal(syscall.SIGCONT)
		for name, text := range files {
			if text == "" {
				a.remove(name)
			} else {
				a.write(name, text)
			}
		}
		a.commands(func(db []command) []command {
			like := db[0]
			db = slices.DeleteFunc(db, func(c command) bool { return files[filepath.Base(c.File)] != "" || !a.has(filepath.Base(c.File)) })
			for name, text := range files {
				if text != "" {
					args := slices.Clone(like.Arguments)
					n := len(args)
					args[n-3], args[n-1] = name, name+".o"
					db = append(db, command{a.dir, filepath.Join(a.dir, name), args})
				}
			}
			return db
		})
	})
}

// owned starts a program that prints what f in a says, for .c or .cpp files.
func owned(t *testing.T, ext, a string, flags ...string) *app {
	t.Helper()
	p := buildFiles(t, map[string]string{"main" + ext: printing("long f(void);\n", "pid=%d v=%ld", "(int)getpid(), f()"), "a" + ext: a}, func(string) []string { return []string{"-g", "-O0"} })
	p.start(os.Getenv("HOTCRAFT_FAST"), flags)
	return p
}

func eachLanguage(t *testing.T, test func(t *testing.T, ext string)) {
	for _, ext := range []string{".c", ".cpp"} {
		t.Run(ext[1:], func(t *testing.T) {
			t.Parallel()
			test(t, ext)
		})
	}
}

func bumping(code string) string { return "long f(void) { g += 1; return " + code + "000000 + g; }\n" }

const (
	own    = "static long g = 100;\n"
	plain  = "long g = 100;\n"
	theirs = "extern long g;\n"
	other  = "long other(void) { return 1; }\n"
)

// Whatever way a variable goes from file to file, it keeps its value.
func TestVariableGoesAround(t *testing.T) {
	t.Parallel()
	type step struct {
		a, b string // "-" isn't saved
		code string // of f after that
	}
	for _, c := range []struct {
		name  string
		first string
		steps []step
	}{
		{"out and back", own, []step{{theirs + bumping("2"), plain, "2"}, {own + bumping("3"), "", "3"}, {theirs + bumping("4"), plain, "4"}}},
		{"out and back, not static", own, []step{{theirs + bumping("2"), plain, "2"}, {plain + bumping("3"), "", "3"}, {theirs + bumping("4"), plain, "4"}}},
		{"with its function", own, []step{{other, own + bumping("2"), "2"}, {own + bumping("3"), "", "3"}, {other, own + bumping("4"), "4"}}},
		{"first the function", own, []step{{plain + other, "-", "1"}, {"-", theirs + bumping("2"), "2"}, {own + bumping("3"), "", "3"}}},
		{"emptied first", own, []step{{other, "-", "1"}, {"-", own + bumping("2"), "2"}}},
		{"gone in between", plain, []step{{theirs + bumping("2"), plain, "2"}, {"long f(void) { return 0; }\n", "", "0"}, {theirs + bumping("4"), plain, "4"}, {own + bumping("5"), other, "5"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			eachLanguage(t, func(t *testing.T, ext string) {
				a := owned(t, ext, c.first+bumping("1"))
				pid, last := a.next()["pid"], 0
				for i, s := range c.steps {
					if v := a.next().num("v") % 1000000; v > 0 {
						last = v
					}
					files := map[string]string{}
					for name, text := range map[string]string{"a" + ext: s.a, "b" + ext: s.b} {
						if text != "-" {
							files[name] = text
						}
					}
					said := a.lists(files)
					st := a.next()
					a.want(st, "pid", pid)
					if v := st.num("v"); v/1000000 != int(s.code[0]-'0') || v >= 1000000 && v%1000000 <= last {
						t.Fatalf("save %d: v=%d, and g was %d: %s", i+1, v, last, said)
					}
				}
			})
		})
	}
}

// Both files have a variable of their own now: the new one can't have the value too.
func TestVariableOfItsOwn(t *testing.T) {
	t.Parallel()
	eachLanguage(t, func(t *testing.T, ext string) {
		const add = "long add(void) { return g += 1; }\n"
		a := owned(t, ext, plain+add+bumping("1"))
		a.lists(map[string]string{"a" + ext: "long add(void);\n" + theirs + strings.Replace(bumping("2"), "g += 1", "add()", 1), "b" + ext: plain + add})
		said := a.lists(map[string]string{"a" + ext: "long add(void);\n" + own + strings.Replace(bumping("3"), "g += 1", "add(); g += 1", 1)})
		contains(t, said, "a"+ext+" has its own g now, which began with its initial value. The one in b"+ext+" keeps its value")
	})
}

// What was refused because two files had it goes live when one of them is gone.
func TestVariableTwice(t *testing.T) {
	t.Parallel()
	eachLanguage(t, func(t *testing.T, ext string) {
		a := owned(t, ext, own+bumping("1"))
		a.lists(map[string]string{"a" + ext: theirs + bumping("2"), "b" + ext: plain})
		contains(t, a.lists(map[string]string{"a" + ext: plain + bumping("3")}), "only one of them can be part of the program")
		last := a.next().num("v")
		a.want(state{"code": itoa(last / 1000000)}, "code", "2")
		a.lists(map[string]string{"b" + ext: ""})
		a.poll("the new code", func() bool { time.Sleep(pause()); return a.next().num("v") >= 3000000 })
		if v := a.next().num("v") % 1000000; v <= last%1000000 {
			t.Errorf("g was %d, is %d", last%1000000, v)
		}
	})
}

// building starts a program that hcc builds from the files that the file sources names, with
// the options in the file options.
func building(t *testing.T, files map[string]string, level string) *app {
	t.Helper()
	a := buildFiles(t, files, func(string) []string { return []string{"-g", level, "-DK=1"} })
	cc := env("CC", "cc")
	a.write("options", "-DK=1")
	a.write("sources", "main.c a.c b.c")
	a.write("again.sh", "cd '"+a.dir+"'\nopts=$(cat options)\ntouch at.build\nwhile [ -e before.build ]; do sleep 0.02; done\nobjs=\nfor f in $(cat sources); do\n\t"+
		cc+" -g "+level+" $opts -c $f -o $f.o || exit 1\n\tobjs=\"$objs $f.o\"\ndone\n"+env("CXX", "c++")+" -g -o app -pthread $objs\n")
	return a
}

var twoFiles = map[string]string{
	"main.c": printing("long f(void);\n", "pid=%d v=%ld", "(int)getpid(), f()"),
	"a.c":    "long g(void);\nlong f(void) { return 1000 + g(); }\n",
	"b.c":    "long g(void) { return K; }\n",
}

// A file gets another name in two steps, and the old one is still there: the restart that
// this needs is only of use with a build.
func TestRestartForCopiedFile(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"-O0", "-O2"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			a := building(t, twoFiles, level)
			a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/again.sh'"})
			a.hears(func() {
				a.cmd.Process.Signal(syscall.SIGSTOP)
				defer a.cmd.Process.Signal(syscall.SIGCONT)
				a.write("bnew.c", "long g(void) { return 2; }\n")
				a.write("sources", "main.c a.c bnew.c")
				a.commands(func(db []command) []command {
					for i := range db {
						if filepath.Base(db[i].File) == "b.c" {
							db[i].File = filepath.Join(a.dir, "bnew.c")
							n := len(db[i].Arguments)
							db[i].Arguments[n-3], db[i].Arguments[n-1] = "bnew.c", "bnew.c.o"
						}
					}
					return db
				})
			})
			a.poll("the new file", func() bool { return a.next()["v"] == "1002" })
			a.patched(a.edit("bnew.c", "return 2;", "return 3;"), "g")
			a.want(a.next(), "v", "1003")
		})
	}
}

// The build has read the options, and then the list of commands gets others, before anything
// is compiled.
func TestOptionsChangedDuringBuild(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"-O0", "-O2"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			a := building(t, twoFiles, level)
			a.env = append(a.env, "HOTCRAFT_RESTART=build")
			a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/again.sh'"})
			from := len(a.snapshot(&a.log))
			a.touch("before.build")
			a.remove("at.build")
			a.cmd.Process.Signal(syscall.SIGQUIT)
			a.exists("at.build")
			a.commands(func(db []command) []command {
				for _, c := range db {
					c.Arguments[slices.Index(c.Arguments, "-DK=1")] = "-DK=5"
				}
				return db
			})
			a.write("options", "-DK=5")
			time.Sleep(50 * time.Millisecond)
			a.remove("before.build")
			a.poll("the new options", func() bool { return a.next()["v"] == "1005" })
			a.waitLogFrom(from, "● restarted")
			a.patched(a.edit("b.c", "return K;", "return K + 1;"), "g")
			a.want(a.next(), "v", "1006")
		})
	}
}

// leveled is owned with a helper file and with optimisation or without.
func leveled(t *testing.T, ext, level string, files map[string]string) *app {
	t.Helper()
	all := map[string]string{"main" + ext: printing("long f(void);\n", "pid=%d v=%ld", "(int)getpid(), f()")}
	for n, text := range files {
		all[n+ext] = text
	}
	a := buildFiles(t, all, func(string) []string { return []string{"-g", level} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	return a
}

func eachLevel(t *testing.T, test func(t *testing.T, ext, level string)) {
	t.Parallel()
	eachLanguage(t, func(t *testing.T, ext string) {
		for _, level := range []string{"-O0", "-O2"} {
			t.Run(level, func(t *testing.T) {
				t.Parallel()
				test(t, ext, level)
			})
		}
	})
}

// A deleted function had static variables. Later another file gets new ones with the same names.
func TestNamesOfDeletedVariables(t *testing.T) {
	const (
		one = "long one(void) { return 1; }\n"
		two = "long two(void) { return 2; }\n"
		was = "static int ready; static long val;\nlong fa(void) { if (!ready) { ready = 1; val = 100; } return val; }\n"
	)
	for name, now := range map[string]string{
		"same size":  strings.NewReplacer("fa", "fb", "100", "500").Replace(was),
		"other size": "static char val[64];\nlong fb(void) { val[0]++; return 499 + (val[0] != 0); }\n",
	} {
		t.Run(name, func(t *testing.T) {
			eachLevel(t, func(t *testing.T, ext, level string) {
				a := leveled(t, ext, level, map[string]string{"u": "long fa(void);\nlong f(void) { return fa(); }\n", "a": one + was, "b": two})
				first := a.next()
				a.want(first, "v", "100")
				a.patched(a.lists(map[string]string{"u" + ext: "long two(void);\nlong f(void) { return two(); }\n", "a" + ext: one}), "*")
				a.want(a.next(), "v", "2", "pid", first["pid"])
				a.patched(a.lists(map[string]string{"u" + ext: "long fb(void);\nlong f(void) { return fb(); }\n", "b" + ext: two + now}), "*")
				a.want(a.next(), "v", "500", "pid", first["pid"])
			})
		})
	}
}

func TestRenamedSourceWithMistake(t *testing.T) {
	eachLevel(t, func(t *testing.T, ext, level string) {
		a := leveled(t, ext, level, map[string]string{"a": "long f(void) { return 1; }\n"})
		first := a.next()
		contains(t, a.lists(map[string]string{"a" + ext: "", "b" + ext: "long f(void) { return 2 }\n"}), "compile error", "b"+ext)
		a.want(a.next(), "v", "1")
		said := a.edit("b"+ext, "return 2 }", "return 2; }")
		if level == "-O2" {
			contains(t, said, "a restart is needed", " is in b"+ext+" now, and a"+ext+" is optimised")
			return
		}
		a.patched(said, "*")
		a.want(a.next(), "v", "2")
		a.patched(a.edit("b"+ext, "return 2;", "return 3;"), "*")
		a.want(a.next(), "v", "3", "pid", first["pid"])
	})
}

// A save that is refused takes a source from the list, and the next one brings it back. Later
// it gets another name.
func TestSourceBackAfterRefusal(t *testing.T) {
	t.Parallel()
	eachLanguage(t, func(t *testing.T, ext string) {
		a := leveled(t, ext, "-O0", map[string]string{"a": "long f(void) { return 1; }\n"})
		first := a.next()
		a.patched(a.edit("a"+ext, "return 1;", "return 2;"), "*")
		contains(t, a.lists(map[string]string{"a" + ext: "", "b" + ext: "long nothere(long);\nlong f(void) { return nothere(1); }\n"}), "not patched", "the program has no nothere")
		a.patched(a.lists(map[string]string{"a" + ext: "long f(void) { return 3; }\n", "b" + ext: ""}), "*")
		a.want(a.next(), "v", "3", "pid", first["pid"])
		a.patched(a.edit("a"+ext, "return 3;", "return 4;"), "*")
		a.want(a.next(), "v", "4", "pid", first["pid"])
		for _, no := range []string{"Nothing in the program uses it yet", "doesn't have a" + ext} {
			if n := a.logged(no); n > 0 {
				t.Errorf("hcc says %q", no)
			}
		}
		a.patched(a.lists(map[string]string{"a" + ext: "", "c" + ext: "long f(void) { return 5; }\n"}), "*")
		a.want(a.next(), "v", "5", "pid", first["pid"])
	})
}

// A constant that other files use goes to a new file, and changes there.
func TestConstantInNewFile(t *testing.T) {
	const use = "extern const char k[8];\nlong f(void) { return k[0]; }\n"
	text := func(s string) string { return "extern const char k[8];\nconst char k[8] = \"" + s + "\";\n" }
	for _, first := range []string{"AAA", "BBB"} {
		t.Run("first "+first, func(t *testing.T) {
			eachLevel(t, func(t *testing.T, ext, level string) {
				a := leveled(t, ext, level, map[string]string{"a": text("AAA") + use})
				was := a.next()
				a.want(was, "v", "65")
				a.lists(map[string]string{"a" + ext: use, "b" + ext: text(first)})
				a.want(a.next(), "v", itoa(int(first[0])))
				a.patched(a.edit("b"+ext, first, "CCC"), "*")
				a.want(a.next(), "v", "67")
				a.lists(map[string]string{"b" + ext: "", "c" + ext: text("CCC")})
				a.patched(a.edit("c"+ext, "CCC", "DDD"), "*")
				a.want(a.next(), "v", "68", "pid", was["pid"])
			})
		})
	}
}

// The constant changes while it is static.
func TestConstantStaticForAWhile(t *testing.T) {
	t.Parallel()
	const own = "long h(void);\nlong f(void) { return k[0] + 1000 * h(); }\n"
	a := leveled(t, ".c", "-O0", map[string]string{"a": "const char k[8] = \"AAA\";\n" + own, "b": "long h(void) { return 1; }\n"})
	first := a.next()
	a.want(first, "v", "1065")
	a.patched(a.lists(map[string]string{"a.c": "static const char k[8] = \"BBB\";\n" + own}), "*")
	a.want(a.next(), "v", "1066")
	a.patched(a.lists(map[string]string{"a.c": "const char k[8] = \"BBB\";\n" + own, "b.c": "extern const char k[8];\nlong h(void) { return k[0]; }\n"}), "*")
	a.want(a.next(), "v", "66066", "pid", first["pid"])
}
