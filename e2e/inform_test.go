package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOnPatch(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	notifier := "notify-send"
	if runtime.GOOS == "darwin" {
		notifier = "osascript"
	}
	bin := filepath.Join(a.dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, notifier), []byte("#!/bin/sh\nfor last; do title=$text text=$last; done\necho \"$title|\"$text >> \""+a.dir+"/shown\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.env = append(a.env, "PATH="+bin+":"+os.Getenv("PATH"))
	a.write("note.sh", `echo "$HOTCRAFT_RESULT pid=$HOTCRAFT_PID" $HOTCRAFT_FUNCTIONS $HOTCRAFT_FILES >> results
`)
	a.configured(settings{"build": "sh build.sh", "on_patch": "sh note.sh", "notify": true})
	first := a.next()
	notes := 0
	told := func(result, notification string) {
		t.Helper()
		notes++
		for file, want := range map[string]string{"results": result, "shown": notification} {
			var lines []string
			a.poll(want, func() bool {
				lines = strings.Split(strings.TrimSpace(a.text(file)), "\n")
				return len(lines) >= notes && lines[notes-1] != ""
			})
			if !strings.HasPrefix(lines[notes-1], want) {
				t.Errorf("%s: %q, want %q", file, lines[notes-1], want)
			}
		}
	}
	main, header := filepath.Join(a.dir, "main.cpp"), filepath.Join(a.dir, "app.h")

	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	told("patched pid="+first["pid"]+" label() "+main, "Patched: app|patched label() · ")
	a.edit("main.cpp", `return "v2";`, `return nothing;`)
	told("error pid="+first["pid"]+" "+main, "Error: app|main.cpp:")
	a.edit("main.cpp", `return nothing;`, `return "v2";`)
	now := a.restarted(first, "app.h", "int a, b;", "int a, b, c;")
	told("refused pid="+first["pid"]+" "+header, "Not patched: app|not patched, a restart is needed")
	told("restarted pid="+now["pid"], "Restarted: app|restarted · pid "+now["pid"])
}
