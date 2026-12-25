package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const steps = "static enum { FIRST, SECOND } step = SECOND;\nint stepped(void) { return step == SECOND; }\n"

var oddFiles = map[string]string{
	"main.c": `#include <stdio.h>
#include <unistd.h>
#include "shared.h"
int main(void) {
  for (int n = 1;; n++) {
    printf("n=%d low=%d vendor=%d pre=%d blob=%.*s pair=%d hook=%d interp=%d\n", n, low(), vendor(), pre(), blob_size(), blob_text(), unpack(pack(5)), hook(), interp(3));
    fflush(stdout);
    usleep(20000);
  }
}
`,
	"shared.h": `#define SCALE 2
#define MORE
int low(void);
int vendor(void);
int pre(void);
int blob_size(void);
const char *blob_text(void);
int pack(int);
int unpack(int);
int hook(void);
int interp(int);
`,
	"low.S": `#ifdef __APPLE__
#define low _low
#endif
.text
.globl low
.p2align 4
low:
#ifdef __aarch64__
  mov w0, #1
  ret
#else
  movl $1, %eax
  ret
#endif
#ifdef __linux__
.section .note.GNU-stack,"",@progbits
#endif
`,
	"vendor/lib.h": "static int vendored(void) { return 5; }\n",
	"vendor.c":     "#include <lib.h>\n#include \"shared.h\"\nint vendor(void) { return vendored() * TIMES; }\n",
	"vendor.rsp":   "-isystem vendor\n-DTIMES=10 -c -o vendor.c.o\n",
	"blob.txt":     "one",
	"pre.h":        "#define PRE 7\n",
	"pre.c":        "int pre(void) { return PRE; }\n",
	"blob.c": `#include "shared.h"
#ifdef __APPLE__
#define NAME(x) "_" x
#define PLACE ".section __TEXT,__const"
#else
#define NAME(x) x
#define PLACE ".section .rodata.blob,\"a\""
#endif
__asm__(PLACE "\n.globl " NAME("blob") "\n" NAME("blob") ":\n.incbin \"blob.txt\"\n.globl " NAME("blob_end") "\n" NAME("blob_end") ":\n.byte 0\n.text\n");
extern const char blob[], blob_end[];
int blob_size(void) { return (int)(blob_end - blob); }
const char *blob_text(void) { return blob; }
`,
	"pack.c":   "#include \"shared.h\"\nstruct Held { int n; MORE };\nstatic struct Held held;\nint pack(int n) { held.n++; return n * SCALE; }\n" + steps,
	"unpack.c": "#include \"shared.h\"\nint unpack(int n) { return n / SCALE; }\n",
	"weak.c": `#include "shared.h"
__attribute__((weak)) int hook(void) { return 1; }
int interp(int n) {
  static void *steps[] = {&&add, &&twice, &&done};
  int at = 0;
  goto *steps[at];
add:
  n += 1;
  goto *steps[++at];
twice:
  n *= 2;
  goto *steps[++at];
done:
  return n;
}
`,
	"strong.c": "#include \"shared.h\"\nint strong(void) { return 2; }\n",
}

func buildFiles(t *testing.T, files map[string]string) *app {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	var db []map[string]any
	link := []string{env("CC", "cc"), "-g", "-o", "app"}
	for name, src := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name := range files {
		if ext := filepath.Ext(name); ext != ".c" && ext != ".S" {
			continue
		}
		args := []string{env("CC", "cc"), "-g", "-O0", name}
		if name == "pre.c" {
			args = append(args, a.precompile("pre.h")...)
		}
		if name == "pack.c" && runtime.GOOS == "linux" {
			args = append(args, "-gsplit-dwarf")
		}
		if name == "vendor.c" {
			args = append(args, "@vendor.rsp")
		} else {
			args = append(args, "-c", "-o", name+".o")
		}
		a.sh(args...)
		link = append(link, name+".o")
		db = append(db, map[string]any{"directory": dir, "file": name, "arguments": args})
	}
	a.sh(link...)
	b, _ := json.Marshal(db)
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return a
}

// precompile returns the options that use the header, as CMake gives them.
func (a *app) precompile(header string) []string {
	made := filepath.Join(a.dir, header)
	cc := []string{env("CC", "cc"), "-g", "-O0", "-fPIC", "-x", "c-header", header, "-o"}
	if strings.Contains(cc[0], "clang") || runtime.GOOS == "darwin" {
		a.sh(append(cc, header+".pch")...)
		return []string{"-fPIC", "-Winvalid-pch", "-Xclang", "-include-pch", "-Xclang", made + ".pch", "-Xclang", "-include", "-Xclang", made}
	}
	a.sh(append(cc, header+".gch")...)
	return []string{"-fPIC", "-Winvalid-pch", "-include", made}
}

// refusedEvent checks what editors hear about the last save.
func (a *app) refusedEvent(why string) {
	a.t.Helper()
	l := a.status().Last
	if l == nil || l.Event != "refused" || !slices.ContainsFunc(l.Reasons, func(r string) bool { return strings.HasPrefix(r, why) }) {
		a.t.Errorf("the last event is %+v, want %q", l, why)
	}
}

func TestOddFiles(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, oddFiles)
	a.start("off", nil)
	a.want(a.next(), "low", "1", "vendor", "50", "pre", "7", "blob", "one", "pair", "5", "hook", "1", "interp", "8")

	a.patched(a.edit("vendor/lib.h", "return 5", "return 6"), "vendored")
	a.want(a.next(), "vendor", "60")
	a.patched(a.edit("pre.h", "7", "8"), "pre")
	a.want(a.next(), "pre", "8")
	a.patched(a.edit("weak.c", "n += 1", "n += 2"), "interp")
	a.want(a.next(), "interp", "10")
	a.patched(a.edit("weak.c", "n += 2;", "n += 2; n++;"), "interp")
	a.want(a.next(), "interp", "12")
	a.patched(a.edit("strong.c", "int strong(void) { return 2; }", "int hook(void) { return 2; }"), "hook")
	a.want(a.next(), "hook", "2")
	a.edit("weak.c", "return 1;", "return 3;")
	a.want(a.next(), "hook", "2")
	a.edit("unpack.c", "int unpack(", "int strong(void) { return 2; }\nint hook(void) { return 4; }\nint unpack(")
	a.waitLog("hook is in strong.c and in unpack.c")
	a.refusedEvent("hook is in strong.c and in unpack.c")
	a.want(a.next(), "hook", "2")
	a.edit("strong.c", "int hook(void) { return 2; }", "")
	a.want(a.next(), "hook", "4")

	a.edit("shared.h", "#define SCALE 2\n#define MORE", "#define SCALE 4\n#define MORE int more;")
	a.waitLog("the layout of Held changed")
	a.want(a.next(), "pair", "5")
	a.edit("pack.c", "MORE", "")
	a.want(a.next(), "pair", "5")

	a.edit("pack.c", steps, "")
	a.edit("pack.c", "#include", strings.Replace(steps, "FIRST", "ZEROTH, FIRST", 1)+"#include")
	a.waitLog("the values of the enum of step changed")
	a.refusedEvent("the values of the enum of step changed")

	if said := a.edit("blob.txt", "one", "two"); strings.Contains(said, "✓") {
		a.want(a.next(), "blob", "two")
	}
	if said := a.edit("blob.txt", "two", "longer"); strings.Contains(said, "✓") {
		a.want(a.next(), "blob", "longer")
	}

	press := func() string {
		from := len(a.snapshot(&a.log))
		a.cmd.Process.Signal(syscall.SIGQUIT)
		return a.waitLogFrom(from, "restarted")
	}
	rounds := a.next().num("n")
	if said := press(); !strings.Contains(said, "● restarted") {
		t.Errorf("no restart: %s", said)
	}
	st := a.next()
	if st.num("n") >= rounds {
		t.Errorf("still the old process: %v", st)
	}
	a.want(st, "low", "1", "vendor", "60", "blob", "longer", "pair", "5", "hook", "4", "interp", "12")

	a.edit("low.S", "movl $1", "movl $2")
	a.waitLog("low.S is assembly, which hotcraft can't patch")
	a.refusedEvent("low.S is assembly, which hotcraft can't patch")
	from := len(a.snapshot(&a.log))
	if said := press(); !strings.Contains(said, "not restarted: build the program again") {
		t.Errorf("a restart without low.S: %s", said)
	}
	a.waitLogFrom(from+1, "low.S is assembly")
	a.want(a.next(), "low", "1")
}

// TestEditors edits through symbolic links, and leaves the files next to a
// source that editors do.
func TestEditors(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, oddFiles)
	real := a.dir
	link := filepath.Join(t.TempDir(), "link")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(os.Symlink(real, link))
	db, err := os.ReadFile(filepath.Join(real, "compile_commands.json"))
	check(err)
	check(os.WriteFile(filepath.Join(real, "compile_commands.json"), []byte(strings.ReplaceAll(string(db), real, link)), 0o644))
	check(os.Rename(filepath.Join(real, "strong.c"), filepath.Join(real, "elsewhere.c")))
	check(os.Symlink("elsewhere.c", filepath.Join(real, "strong.c")))
	a.dir = link
	a.start("off", nil)

	a.patched(a.edit("vendor.c", "* TIMES", "* TIMES + 1"), "vendor")
	a.dir = real
	a.patched(a.edit("vendor.c", "* TIMES + 1", "* TIMES + 2"), "vendor")
	a.want(a.next(), "vendor", "52")
	a.patched(a.edit("elsewhere.c", "int strong(void) { return 2; }", "int hook(void) { return 7; }"), "hook")
	a.want(a.next(), "hook", "7")

	said := len(a.snapshot(&a.log))
	src, err := os.ReadFile(filepath.Join(real, "pack.c"))
	check(err)
	for _, n := range []string{"pack.c~", ".pack.c.swp", "4913", "#pack.c#", ".pack.c.kate-swp", "pack.c.orig"} {
		check(os.WriteFile(filepath.Join(real, n), src, 0o644))
	}
	check(os.Symlink("me@host.123:456", filepath.Join(real, ".#pack.c")))
	check(os.Remove(filepath.Join(real, "4913")))
	a.next()
	if log := a.snapshot(&a.log)[said:]; len(log) > 0 {
		t.Errorf("hotcraft said %q about files that aren't sources", log)
	}
	check(os.Rename(filepath.Join(real, "pack.c"), filepath.Join(real, "pack.c~")))
	check(os.WriteFile(filepath.Join(real, "new"), []byte(strings.Replace(string(src), "n * SCALE", "(n + 1) * SCALE", 1)), 0o644))
	check(os.Rename(filepath.Join(real, "new"), filepath.Join(real, "pack.c")))
	a.poll("the renamed file", func() bool { return a.next()["pair"] == "6" })
}
