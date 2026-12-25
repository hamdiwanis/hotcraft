package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

var oddFiles = map[string]string{
	"main.c": `#include <stdio.h>
#include <unistd.h>
#include "shared.h"
int main(void) {
  for (int n = 1;; n++) {
    printf("n=%d pair=%d interp=%d\n", n, unpack(pack(5)), interp(3));
    fflush(stdout);
    usleep(20000);
  }
}
`,
	"shared.h": `#define SCALE 2
#define MORE
int pack(int);
int unpack(int);
int interp(int);
`,
	"pack.c":   "#include \"shared.h\"\nstruct Held { int n; MORE };\nstatic struct Held held;\nint pack(int n) { held.n++; return n * SCALE; }\n",
	"unpack.c": "#include \"shared.h\"\nint unpack(int n) { return n / SCALE; }\n",
	"weak.c": `#include "shared.h"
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
		if filepath.Ext(name) != ".c" {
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
	a.want(a.next(), "pair", "5", "interp", "8")

	a.patched(a.edit("weak.c", "n += 1", "n += 2"), "interp")
	a.want(a.next(), "interp", "10")
	a.patched(a.edit("weak.c", "n += 2;", "n += 2; n++;"), "interp")
	a.want(a.next(), "interp", "12")

	a.edit("shared.h", "#define SCALE 2\n#define MORE", "#define SCALE 4\n#define MORE int more;")
	a.waitLog("the layout of Held changed")
	a.want(a.next(), "pair", "5")
	a.edit("pack.c", "MORE", "")
	a.want(a.next(), "pair", "5")
}
