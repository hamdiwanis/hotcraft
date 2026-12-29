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
