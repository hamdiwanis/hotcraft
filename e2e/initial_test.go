package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

const tunedMain = `#include <stdio.h>
#include <string.h>
#include <unistd.h>
#include "b.h"
static int speed = 5;
static int counter = 100;
static int given = 7;
static const char *word = "one";
static int table[] = {1, 2, 3, 4};
static struct { int a; double b; char c[4]; } settings = {1, 2.5, "abc"};
static struct { int x; short y; } places[2] = {{1, 1}, {2, 2}};
static struct enemy { int life; float speed; } enemies[3] = {{1, 1}, {2, 2}, {3, 3}};
static int life(int i) { char text[16]; struct enemy *e = &enemies[i]; snprintf(text, sizeof text, "%d", i); return text[0] == '1' ? e->life : -e->life; }
float gravity = 9.5;
int once = 3;
int late(int n) { return n == -1 ? once++ : once; }
int *address(void) { return &given; }
int main(void) {
	for (int tick = 1;; tick++) {
		static int step = 3;
		counter += step;
		printf("tick=%d pid=%d speed=%d counted=%d given=%d word=%s table=%d settings=%d,%.1f,%c places=%d,%d gravity=%.1f twice=%.1f far=%d step=%d life=%d once=%d\n", tick, (int)getpid(), speed, counter > 100 && counter < 1000000,
			given, word, table[tick % 2 + 1] * 0 + table[2], settings.a, settings.b, settings.c[1], places[tick % 2 * 0 + 1].x, places[0].y, gravity, twice(), entry(1), step, life(1), late(tick));
		fflush(stdout);
		usleep(20000);
	}
}
`

const tunedOther = `#include "b.h"
int far[] = {5, 6, 7};
float twice(void) { return gravity * 2; }
int entry(int i) { return far[i]; }
`

const tunedHeader = `#ifdef __cplusplus
extern "C" {
#endif
extern float gravity;
extern int far[];
float twice(void);
int entry(int i);
#ifdef __cplusplus
}
#endif
`

// A new initial value goes live in a variable that the program only reads.
func TestInitialValues(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{"c", "cpp"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()
			main, other := "main."+ext, "b."+ext
			text := tunedMain
			if ext == "cpp" {
				text = strings.Replace(text, "static int speed = 5;", "namespace game { static int speed = 5; }\nusing game::speed;", 1)
			}
			a := buildFiles(t, map[string]string{main: text, other: tunedOther, "b.h": tunedHeader}, func(string) []string { return []string{"-g", "-O0"} })
			a.startBuild()
			pid := a.next()["pid"]
			for _, c := range []struct {
				file, old, new string
				set            string // what goes live, if it does
				pairs          []string
			}{
				{main, "speed = 5", "speed = 6", "speed", []string{"speed", "6"}},
				{main, "counter = 100", "counter = 2000000", "", []string{"counted", "1"}},
				{main, "given = 7", "given = 8", "", []string{"given", "7"}},
				{main, `"one"`, `"two"`, "word", []string{"word", "two"}},
				{main, "{1, 2, 3, 4}", "{1, 20, 30, 40}", "table", []string{"table", "30"}},
				{main, `{1, 2.5, "abc"}`, `{2, 3.5, "xyz"}`, "settings", []string{"settings", "2,3.5,y"}},
				{main, "{{1, 1}, {2, 2}}", "{{3, 4}, {5, 6}}", "places", []string{"places", "5,4"}},
				{main, "gravity = 9.5", "gravity = 1.5", "gravity", []string{"gravity", "1.5", "twice", "3.0"}},
				{main, "step = 3", "step = 4", "step", []string{"step", "4"}},
				{main, "{2, 2}, {3, 3}", "{20, 2}, {3, 3}", "enemies", []string{"life", "20"}},
				{main, "once = 3", "once = 4", "", []string{"once", "3"}},
				{other, "{5, 6, 7}", "{50, 60, 70}", "far", []string{"far", "60"}},
				{main, "speed = 6", "speed = 0", "speed", []string{"speed", "0"}},
				{main, "speed = 0", "speed = 9", "speed", []string{"speed", "9"}},
			} {
				said := a.edit(c.file, c.old, c.new)
				if c.set == "" {
					contains(t, said, "no function changed", "kept the current value of ")
				} else if line, _, _ := strings.Cut(said, "\n"); !strings.Contains(line, "✓ ") || !strings.Contains(line, c.set) || !strings.Contains(line, " has its new initial value now · ") || strings.Contains(said, "kept the current value") {
					t.Errorf("%s: %s", c.new, said)
				}
				a.want(a.next(), append(c.pairs, "pid", pid)...)
			}

			said := a.edit(main, "speed = 9", "speed = 10", "n == -1", "n == -2", "once = 4", "once = 5")
			a.patched(said, map[string]string{"c": "late", "cpp": "late(int)"}[ext])
			contains(t, said, "speed has its new initial value now", "kept the current value of ")
			a.want(a.next(), "speed", "10", "given", "7", "once", "3", "pid", pid)

			// The same save takes away what set it, which may still be under way.
			a.edit(main, "once++ : once", "once : once", "once = 5", "once = 6")
			a.want(a.next(), "once", "3", "pid", pid)
			// Then only an old value is in the way.
			contains(t, a.edit(main, "once = 6", "once = 7"), "kept the current value of ")
			a.want(a.next(), "once", "3", "pid", pid)

			a.edit(main, "{ int x; short y; }", "{ int x; int z; short y; }")
			a.waitLog("↻")
			a.poll("the restart", func() bool { return a.next()["pid"] != pid })
			a.want(a.next(), "speed", "10", "table", "30", "gravity", "1.5", "twice", "3.0", "far", "60", "step", "4", "life", "20", "given", "8", "word", "two", "once", "7")
			a.edit(main, "speed = 10", "speed = 11")
			a.want(a.next(), "speed", "11")
		})
	}
}

const tunedPointers = `#include <stdio.h>
#include <unistd.h>
static int one(void) { return 1; }
static int two(void) { return 2; }
static int low = 10, high = 20;
static const char *title = "first";
static const char *const fixed[] = {"a", "b"};
static struct command { const char *name; int (*run)(void); int n; const char *help; } commands[] = {{"get", one, 1, "gets it"}, {"set", two, 2, "sets it"}};
static int *limit = &low;
static const char *middle = "abcdef" + 2;
static const char *last = "last";
static const char *shown = "shown";
static int same;
static const char *kept;
int main(void) {
	kept = commands[1].name;
	for (int tick = 1;; tick++) {
		struct command *c = &commands[0];
		if (tick == -1) shown = "other";
		same = kept == commands[1].name;
		low += high / 20;
		printf("tick=%d pid=%d title=%s name=%s run=%d n=%d help=%s second=%s limit=%d middle=%s last=%s shown=%s same=%d fixed=%s\n", tick, (int)getpid(), title, c->name, c->run(), c->n, c->help, commands[1].name, *limit > 20 ? 1 : 0, middle, last, shown, same, fixed[1]);
		fflush(stdout);
		usleep(20000);
	}
}
`

// New initial values can have pointers to texts, and to what the program has.
func TestInitialPointers(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{"c", "cpp"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()
			main := "main." + ext
			a := buildFiles(t, map[string]string{main: tunedPointers}, func(string) []string { return []string{"-g", "-O0"} })
			a.startBuild()
			a.poll("a while", func() bool { return a.next().num("tick") > 15 })
			pid := a.next()["pid"]
			for _, c := range []struct {
				old, new string
				set      string // what goes live, if it does
				pairs    []string
			}{
				{`"first"`, `"second one"`, "title", []string{"title", "second"}},
				{`"second one"`, `"3"`, "title", []string{"title", "3"}},
				{`"get"`, `"fetch"`, "commands", []string{"name", "fetch", "second", "set", "same", "1"}},
				{"one, 1,", "two, 5,", "commands", []string{"name", "fetch", "run", "2", "n", "5"}},
				{`"gets it"`, `""`, "commands", []string{"help", "", "run", "2"}},
				{`{"set", two`, `{"put", one`, "commands", []string{"second", "put", "same", "0"}},
				{"&low", "&high", "limit", []string{"limit", "0"}},
				{`"abcdef" + 2`, `"abcdef" + 3`, "middle", []string{"middle", "def"}},
				{`last = "last"`, `last = 0 ? "" : "the_last"`, "last", []string{"last", "the_last"}},
				{`"shown"`, `"seen"`, "", []string{"shown", "shown"}},
			} {
				said := a.edit(main, c.old, c.new)
				if c.set == "" {
					contains(t, said, "kept the current value of ")
				} else if line, _, _ := strings.Cut(said, "\n"); !strings.Contains(line, "✓ "+c.set+" has its new initial value now · ") || strings.Contains(said, "kept the current value") {
					t.Errorf("%s: %s", c.new, said)
				}
				a.want(a.next(), append(c.pairs, "pid", pid)...)
			}

			contains(t, a.edit(main, "static int low", "static int three(void) { return 3; }\nstatic int low", "two, 5", "three, 5"), "✓ commands has its new initial value now")
			a.want(a.next(), "run", "3", "pid", pid)
		})
	}
}

const longerTables = `#include <stdio.h>
#include <string.h>
#include <unistd.h>
static int one(void) { return 1; }
static int two(void) { return 2; }
static struct command { const char *name; int (*run)(void); } commands[] = {{"one", one}, {"two", two}};
int levels[] = {1, 2, 3};
static char title[] = "first";
static char passed[] = "name";
static int used[] = {1, 2};
static int held[] = {1, 2};
static int row[] = {1}, arrow[] = {1};
static int count(void) { return sizeof commands / sizeof *commands; }
static int run(const char *name) {
	for (int i = 0; i < count(); i++) if (!strcmp(commands[i].name, name)) return commands[i].run();
	return 0;
}
static int sum(void) {
	int all = 0;
	for (unsigned i = 0; i < sizeof levels / sizeof *levels; i++) all += levels[i];
	return all;
}
static int uses(void) { return used[0]++ > 0 ? (int)(sizeof used / sizeof *used) : 0; }
static int letters(void) { int n = 0; while (title[n]) n++; return n; }
static const char *name(void) { return passed; }
static void show(int tick, int h) { printf("tick=%d pid=%d rows=%d count=%d one=%d three=%d sum=%d letters=%d name=%s uses=%d held=%d\n", tick, (int)getpid(), (int)(row[0] + arrow[0]), count(), run("one"), run("three"), sum(), letters(), name(), uses(), h); }
int main(void) {
	int *h = held;
	for (int tick = 1;; tick++) {
		show(tick, h[1]);
		fflush(stdout);
		usleep(20000);
	}
}
`

// A table that the program only reads can get more or fewer entries.
func TestLongerTable(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{"c", "cpp"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()
			main := "main." + ext
			a := buildFiles(t, map[string]string{main: longerTables}, func(string) []string { return []string{"-g", "-O0"} })
			a.startBuild()
			pid := a.next()["pid"]
			for _, c := range []struct {
				edits []string
				pairs []string
			}{
				{[]string{`{"two", two}`, `{"two", two}, {"three", one}`}, []string{"count", "3", "one", "1", "three", "1"}},
				{[]string{`{"three", one}`, `{"three", two}`}, []string{"count", "3", "three", "2"}},
				{[]string{"static struct command", "static int three(void) { return 3; }\nstatic struct command", `, {"three", two}`, `, {"3", three}, {"three", three}`}, []string{"count", "4", "three", "3"}},
				{[]string{"{1, 2, 3}", "{1, 2, 3, 4}"}, []string{"sum", "10"}},
				{[]string{"{1, 2, 3, 4}", "{5, 6}"}, []string{"sum", "11"}},
				{[]string{"{5, 6}", "{5, 7}"}, []string{"sum", "12"}},
				{[]string{`"first"`, `"the_second_title"`}, []string{"letters", "16"}},
				{[]string{`"the_second_title"`, `"3"`}, []string{"letters", "1"}},
			} {
				if said := a.edit(main, c.edits...); !strings.Contains(said, "✓ ") {
					t.Errorf("%s: %s", c.edits, said)
				}
				a.want(a.next(), append(c.pairs, "pid", pid)...)
			}
			for _, c := range []struct{ old, new, why string }{
				{"static int row[] = {1}, arrow[] = {1}", "static long row[] = {1}; static int arrow[] = {1, 2}", "the type of row changed"}, // not only that of arrow
				{`"name"`, `"names"`, "the type of passed changed"},
				{"used[] = {1, 2}", "used[] = {1, 2, 3}", "the type of used changed"},
				{"held[] = {1, 2}", "held[] = {1, 4, 3}", "main runs until the program ends, and can't go on in its new code: line "},
			} {
				contains(t, a.edit(main, c.old, c.new), "↻ not patched, a restart is needed\n", c.why)
				a.poll("the program to start again", func() bool { return a.next()["pid"] != pid })
				pid = a.next()["pid"]
			}
		})
	}
}

const menus = `#include <stdio.h>
#include <unistd.h>
struct item { const char *name; int key; };
struct menu { const char *title; const struct item *items; int n; };
static const struct item main_items[] = {{"Open", 1}, {"Save", 2}};
static const struct item edit_items[] = {{"Undo", 3}};
static const int cursor_keys[] = {7, 8};
static struct item own_items[] = {{"Own", 9}};
static struct menu own = {"Own", own_items, 1};
static struct menu menus[] = {{"File", main_items, 2}, {"Edit", edit_items, 1}};
static struct { const int *keys; int at; } cursor = {cursor_keys, 0};
static int keys(void) {
	int all = 0;
	for (unsigned m = 0; m < sizeof menus / sizeof *menus; m++) for (int i = 0; i < menus[m].n; i++) all = all * 10 + menus[m].items[i].key;
	return all;
}
static int first(void) { return menus[1].items[0].key; }
static int owned(void) { return own.items[0].key; }
static int cursors(void) { cursor.at = 1; return cursor.keys[cursor.at]; }
int main(void) {
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d keys=%d first=%d cursor=%d own=%d\n", tick, (int)getpid(), keys(), first(), cursors(), owned());
		fflush(stdout);
		usleep(20000);
	}
}
`

// A table that the program only reads gets a new place too if what it points to does.
func TestTablesOfTables(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{"c", "cpp"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()
			main := "main." + ext
			a := buildFiles(t, map[string]string{main: menus}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "keys", "123", "first", "3", "cursor", "8")
			pid := a.next()["pid"]
			for _, c := range []struct {
				edits []string
				pairs []string
			}{
				{[]string{`{"Save", 2}`, `{"Save", 4}`}, []string{"keys", "143", "first", "3"}},
				{[]string{`{"Save", 4}`, `{"Save", 4}, {"Quit", 5}`, "main_items, 2", "main_items, 3"}, []string{"keys", "1453", "first", "3"}},
				{[]string{`{"Undo", 3}`, `{"Undo", 3}, {"Redo", 6}`, "edit_items, 1", "edit_items, 2"}, []string{"keys", "14536", "first", "3"}},
				{[]string{`{"Undo", 3}`, `{"Undo", 8}`}, []string{"keys", "14586", "first", "8"}},
				{[]string{"{\"Edit\", edit_items, 2}", "{\"Edit\", edit_items, 2}, {\"Help\", main_items, 1}"}, []string{"keys", "145861", "first", "8"}},
				{[]string{"main_items, 1}", "main_items, 2}"}, []string{"keys", "1458614", "first", "8"}},
			} {
				if said := a.edit(main, c.edits...); !strings.Contains(said, "✓ ") || strings.Contains(said, "kept the current") {
					t.Errorf("%s: %s", c.edits, said)
				}
				a.want(a.next(), append(c.pairs, "cursor", "8", "pid", pid)...)
			}
			a.refused(a.edit(main, "cursor_keys[] = {7, 8}", "cursor_keys[] = {7, 9, 8}"), "cursor holds the address of cursor_keys, which moves")
			a.edit(main, "cursor_keys[] = {7, 9, 8}", "cursor_keys[] = {7, 8}")
			// What leads to them could change them.
			a.refused(a.edit(main, `{"Own", 9}`, `{"Own", 9}, {"More", 1}`), "the type of own_items changed")
			a.want(a.next(), "cursor", "8", "own", "9", "pid", pid)
		})
	}
}

// Two files use the table, or the table is in a library.
func TestLongerTableElsewhere(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"program", "library", "both"} {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"table.h": "struct entry { const char *name; int n; };\n#define MANY 2\n#define ENTRIES {\"a\", 1}, {\"b\", 2}\nextern struct entry entries[MANY];\nint all(void);\n",
				"table.c": "#include \"table.h\"\nstruct entry entries[MANY] = {ENTRIES};\nint all(void) { int n = 0; for (unsigned i = 0; i < sizeof entries / sizeof *entries; i++) n += entries[i].n; return n; }\n",
				"main.c": `#include "table.h"
#include <stdio.h>
#include <unistd.h>
static int last(void) { return entries[sizeof entries / sizeof *entries - 1].n; }
int main(void) {
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d all=%d last=%d\n", tick, (int)getpid(), all(), last());
		fflush(stdout);
		usleep(20000);
	}
}
`,
			}
			if in == "library" {
				files["main.c"] = strings.Replace(files["main.c"], "entries[sizeof entries / sizeof *entries - 1].n", "3", 1)
			}
			a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0", "-fPIC"} })
			cc := []string{env("CC", "cc"), "-g", "-o", "app", "main.c.o", "table.c.o"}
			if in != "program" {
				so := []string{env("CC", "cc"), "-g", "-shared", "table.c.o", "-o", "table.so"}
				if runtime.GOOS == "darwin" {
					so = append(so, "-install_name", "@rpath/table.so")
				}
				a.sh(so...)
				cc[len(cc)-1] = "table.so"
				cc = append(cc, "-Wl,-rpath,"+a.dir)
			}
			a.sh(cc...)
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			pid := a.next()["pid"]
			said := a.edit("table.h", "MANY 2", "MANY 3", `{"b", 2}`, `{"b", 2}, {"c", 3}`)
			if in == "both" {
				contains(t, said, "entries has moved, and another part of the program uses it too")
				return
			}
			contains(t, said, "✓ patched all")
			a.want(a.next(), "all", "6", "last", "3", "pid", pid)
		})
	}
}

// Code that hcc has no source of may change what the program's own only reads.
func TestInitialValueOfStranger(t *testing.T) {
	t.Parallel()
	for _, library := range []bool{false, true} {
		t.Run(map[bool]string{false: "object", true: "library"}[library], func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"a.c": "extern int level, levels[]; int more(int n) { return n == -1 ? ++level + ++levels[0] : 0; }\n",
				"main.c": `#include <stdio.h>
#include <unistd.h>
int level = 1, speed = 1, levels[] = {1, 2};
int more(int);
static int sum(void) { int n = 0; for (unsigned i = 0; i < sizeof levels / sizeof *levels; i++) n += levels[i]; return n; }
int main(void) { for (int tick = 1;; tick++) { printf("tick=%d level=%d speed=%d more=%d sum=%d\n", tick, level, speed, more(tick), sum()); fflush(stdout); usleep(20000); } }
`,
			}, func(string) []string { return []string{"-g", "-O0", "-fPIC"} })
			db := strings.Split(a.text("compile_commands.json"), "},{")
			a.write("compile_commands.json", "[{"+strings.Join(db[1:], "},{"))
			if library {
				cc := []string{env("CC", "cc"), "-shared", "a.c.o", "-o", "a.so"}
				if runtime.GOOS == "darwin" {
					cc = append(cc, "-undefined", "dynamic_lookup", "-install_name", "@rpath/a.so")
				}
				a.sh(cc...)
				a.sh(env("CXX", "c++"), "-g", "-o", "app", "main.c.o", "a.so", "-Wl,-rpath,"+a.dir)
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			contains(t, a.edit("main.c", "level = 1", "level = 2"), "kept the current value of level")
			contains(t, a.edit("main.c", "speed = 1", "speed = 2"), "✓ speed has its new initial value now")
			a.refused(a.edit("main.c", "{1, 2}", "{1, 2, 3}"), "levels would get new memory, but the program has changed it, or uses it in code that hcc has no source of")
			a.want(a.next(), "level", "1", "speed", "2", "more", "0", "sum", "3")
		})
	}
}

// A library's own variables, and those that the program reads in it.
func TestInitialValueInLibrary(t *testing.T) {
	t.Parallel()
	for _, pic := range []string{"-fPIC", "-fPIE"} { // the second has the library's variables in the program
		t.Run(pic, func(t *testing.T) { t.Parallel(); testInitialValueInLibrary(t, pic) })
	}
}

func testInitialValueInLibrary(t *testing.T, pic string) {
	a := buildFiles(t, map[string]string{
		"a.c": "static int own = 1; int ours = 2; int sets = 3; int theirs = 4; static const char *word = \"one\"; const char *text(void) { return word; } int own_and_ours(void) { return own * 100 + ours * 10; }\n",
		"main.c": `#include <stdio.h>
#include <unistd.h>
extern int ours, sets, theirs;
int own_and_ours(void);
const char *text(void);
int main(void) { for (int tick = 1;; tick++) { if (tick == -1) sets = 4; printf("tick=%d read=%d ours=%d sets=%d theirs=%d text=%s\n", tick, own_and_ours(), ours, sets, theirs, text()); fflush(stdout); usleep(20000); } }
`,
	}, func(name string) []string {
		if name == "main.c" {
			return []string{"-g", "-O0", pic}
		}
		return []string{"-g", "-O0", "-fPIC"}
	})
	cc := []string{env("CC", "cc"), "-g", "-shared", "a.c.o", "-o", "a.so"}
	if runtime.GOOS == "darwin" {
		cc = append(cc, "-install_name", "@rpath/a.so")
	}
	a.sh(cc...)
	a.sh(env("CXX", "c++"), "-g", "-o", "app", "main.c.o", "a.so", "-Wl,-rpath,"+a.dir)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "read", "120", "ours", "2", "sets", "3", "theirs", "4")
	contains(t, a.edit("a.c", "own = 1", "own = 5"), "✓ own has its new initial value now")
	contains(t, a.edit("a.c", "ours = 2", "ours = 6"), "✓ ours has its new initial value now")
	contains(t, a.edit("a.c", "sets = 3", "sets = 7"), "kept the current value of sets")
	contains(t, a.edit("a.c", "theirs = 4", "theirs = 8"), "✓ theirs has its new initial value now")
	contains(t, a.edit("a.c", `"one"`, `"another"`), "✓ word has its new initial value now")
	a.want(a.next(), "read", "560", "ours", "6", "sets", "3", "theirs", "8", "text", "another")
}

// The old code of a loop that goes on may not stand the value for the new one.
func TestInitialValueWithOldCode(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": `#include <pthread.h>
#include <stdio.h>
#include <unistd.h>
static int limit = 3, speed = 1;
static int seen;
static void *work(void *p) {
	int room[3];
	for (;;) {
		for (int i = 0; i < limit; i++) room[i] = i;
		seen = room[limit - 1];
		usleep(5000);
	}
	return p;
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, work, 0);
	for (int tick = 1;; tick++) {
		printf("tick=%d limit=%d speed=%d seen=%d\n", tick, limit, speed, seen);
		fflush(stdout);
		usleep(20000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "limit", "3", "seen", "2")
	said := a.edit("main.c", "limit = 3, speed = 1", "limit = 300, speed = 2", "room[3]", "room[300]")
	contains(t, said, "speed has its new initial value now", "kept the current value of limit")
	a.want(a.next(), "limit", "3", "speed", "2", "seen", "2")
}

// The processes that a program forked have the variable too.
func TestInitialValueInForks(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": `#include <stdio.h>
#include <sys/types.h>
#include <unistd.h>
static int speed = 1;
static int scale[2] = {10, 20};
static const char *word = "one";
int main(void) {
	const char *name = fork() ? "main" : "child";
	pid_t parent = getppid();
	for (int tick = 1; getppid() == parent; tick++) {
		char line[200];
		int n = snprintf(line, sizeof line, "tick=%d name=%s speed=%d scale=%d word=%s\n", tick, name, speed, scale[1], word);
		if (write(1, line, n) != n) return 1;
		usleep(20000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.named("child")
	contains(t, a.edit("main.c", "speed = 1", "speed = 2"), "✓ speed has its new initial value now")
	contains(t, a.edit("main.c", "{10, 20}", "{10, 30}"), "✓ scale has its new initial value now")
	contains(t, a.edit("main.c", `"one"`, `"another"`), "✓ word has its new initial value now")
	for _, n := range []string{"main", "child"} {
		a.want(a.named(n), "speed", "2", "scale", "30", "word", "another")
	}
}

// named returns the next state that a process with this name prints.
func (a *app) named(name string) (st state) {
	a.t.Helper()
	n := len(a.snapshot(&a.out))
	a.poll(name+" to print", func() bool {
		for i, l := range a.snapshot(&a.out) {
			if i > n && parse(l)["name"] == name {
				st = parse(l)
			}
		}
		return st != nil
	})
	return st
}
