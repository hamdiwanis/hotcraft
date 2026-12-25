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
    printf("n=%d interp=%d\n", n, interp(3));
    fflush(stdout);
    usleep(20000);
  }
}
`,
	"shared.h": `int interp(int);
`,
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
	a.want(a.next(), "interp", "8")

	a.patched(a.edit("weak.c", "n += 1", "n += 2"), "interp")
	a.want(a.next(), "interp", "10")
	a.patched(a.edit("weak.c", "n += 2;", "n += 2; n++;"), "interp")
	a.want(a.next(), "interp", "12")
}
