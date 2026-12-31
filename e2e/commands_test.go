package e2e

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const loop = `#include <stdio.h>
#include <unistd.h>
int main(int argc, char **argv) {
  if (argc > 1 && chdir(argv[1])) return 1;
  for (int tick = 1; access("quit", F_OK); tick++) {
    printf(FORMAT "\n", tick, VALUES);
    fflush(stdout);
    usleep(5000);
  }
  return 0;
}
`

func printing(head, format, values string) string {
	return head + strings.NewReplacer("FORMAT", `"tick=%d `+format+`"`, "VALUES", values).Replace(loop)
}

// The commands may have other options than the build had: cmake ran again, but
// nothing was built. The struct is laid out in another way then.
func TestCommandsOfAnotherBuild(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"conf.h": "#pragma once\n#ifdef BIG\nstruct S { char pad[64]; int *v; };\n#else\nstruct S { int *v; };\n#endif\nextern struct S s;\nint part(void), plain(void), far(void);\n",
		"part.c": "#include \"conf.h\"\nstatic int seven = 7;\nstruct S s = {.v = &seven};\nint part(void) { return *s.v; }\n",
		"far.c":  "#include \"conf.h\"\nint far(void) { return 1; }\n", "plain.c": "int plain(void) { return 5; }\n",
		"main.c": printing("#include \"conf.h\"\n", "part=%d far=%d plain=%d", "part(), far(), plain()"),
	}
	for name, c := range map[string]struct{ options, built, listed []string }{
		"bigger":     {[]string{"-g", "-O0"}, nil, []string{"-DBIG"}},
		"smaller":    {[]string{"-g", "-O0"}, []string{"-DBIG"}, nil},
		"without -g": {[]string{"-O0"}, nil, []string{"-DBIG"}},
		"optimised":  {[]string{"-g", "-O2"}, nil, []string{"-DBIG"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, files, func(string) []string { return append(append([]string{}, c.options...), c.built...) })
			a.commands(func(db []command) []command {
				for i := range db {
					args := slices.DeleteFunc(db[i].Arguments[1:], func(o string) bool { return slices.Contains(c.built, o) })
					db[i].Arguments = slices.Concat(db[i].Arguments[:1], c.listed, args)
				}
				return db
			})
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
			first := a.next()
			const gives = "isn't what the command for part.c in compile_commands.json gives"
			for _, e := range [][2]string{{"return *s.v;", "return 10 + *s.v;"}, {"return 10 + *s.v;", "return 20 + *s.v;"}} {
				said := a.edit("part.c", e[0], e[1])
				contains(t, said, "↻", gives)
			}
			a.want(a.next(), "part", "7", "pid", first["pid"])
			a.patched(a.edit("plain.c", "return 5;", "return 6;"), "plain")
			a.want(a.next(), "part", "7", "plain", "6")
			why := "S in far.c isn't laid out as part.c in the program, which was built with other options"
			if name == "without -g" {
				why = "part.c in the program was built with other options, and far.c uses conf.h too"
			}
			contains(t, a.edit("far.c", "return 1;", "return *s.v;"), "↻", why)
			a.want(a.next(), "far", "1")

			from := len(a.snapshot(&a.log))
			a.hcc("restart")
			a.waitLogFrom(from, "not restarted: build the program again")
			a.waitLogFrom(from, gives)
		})
	}
}
