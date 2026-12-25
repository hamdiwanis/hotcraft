package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const steps = "static enum { FIRST, SECOND } step = SECOND;\nint stepped(void) { return step == SECOND; }\n"

var oddFiles = map[string]string{
	"main.c": `#include <stdio.h>
#include <unistd.h>
#include "shared.h"
int main(void) {
  for (int n = 1;; n++) {
    printf("n=%d low=%d pair=%d hook=%d interp=%d\n", n, low(), unpack(pack(5)), hook(), interp(3));
    fflush(stdout);
    usleep(20000);
  }
}
`,
	"shared.h": `#define SCALE 2
#define MORE
int low(void);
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
		args = append(args, "-c", "-o", name+".o")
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

func TestOddFiles(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, oddFiles)
	a.start("off", nil)
	a.want(a.next(), "low", "1", "pair", "5", "hook", "1", "interp", "8")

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

	a.edit("low.S", "movl $1", "movl $2")
	a.waitLog("low.S is assembly, which hotcraft can't patch")
	a.want(a.next(), "low", "1")
}
