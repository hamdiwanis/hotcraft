package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The build has compiled part.c, and still links, when it is renamed and edited.
func TestSourceRenamedDuringBuild(t *testing.T) {
	t.Parallel()
	const part = "int part(void) { return 2; }\n"
	a := two(t, map[string]string{"part.c": part})
	rename := func(from, to string) {
		for _, name := range []string{"build.sh", "compile_commands.json"} {
			text := a.text(name)
			a.write(name+".new", strings.NewReplacer(from+".c", to+".c", from+".o", to+".o").Replace(text))
			if err := os.Rename(filepath.Join(a.dir, name+".new"), filepath.Join(a.dir, name)); err != nil { // sh still reads it
				t.Fatal(err)
			}
		}
		if err := os.Remove(filepath.Join(a.dir, from+".c")); err != nil {
			t.Fatal(err)
		}
	}
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild(a.dir)
	a.want(a.next(), "part", "2")
	compiled := a.between()
	from := len(a.snapshot(&a.log))
	go a.hcc("restart")
	compiled()
	a.write("piece.c", strings.Replace(part, "2", "3", 1))
	rename("part", "piece")
	a.release()
	a.waitLogFrom(from, "a file was saved during the build")
	a.waitLogFrom(from, "● restarted")
	now := a.next()
	a.want(now, "part", "3", "other", "1")
	a.patched(a.edit("piece.c", "return 3", "return 4"), "part")
	a.want(a.next(), "pid", now["pid"], "part", "4", "other", "1")
}
