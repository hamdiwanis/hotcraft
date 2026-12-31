// Command realworld edits six well-known programs while they run under hcc,
// and checks each edit by what the program does, not by what hcc says.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/record"
)

const usage = `realworld fetches, builds and runs six programs under hcc, and edits them.

  go run ./tools/realworld [-dir DIR] [-cc gcc|clang] [-only NAMES] [-out FILE] [-now] [-v] [EDIT...]

  -dir DIR    where the programs are fetched and built, outside of the
              repository (default: hotcraft-realworld in your cache folder)
  -cc CC      the compiler (default: gcc on Linux, clang on macOS)
  -only NAMES some of doom,redis,openttd,imgui,tmux,sqlite
  -out FILE   write the results as Markdown
  -now        begin with the edits before hcc has compiled every file
  -v          show what hcc says and what each check returned
  EDIT        run only the edits with this in their name

JOBS is the number of compilers at a time.

It needs git, make, cmake, ninja, autoconf, automake, bison and pkg-config, and
these libraries:
  Debian and Ubuntu: libsdl2-dev libsdl2-mixer-dev libsdl2-net-dev libevent-dev
                     libncurses-dev zlib1g-dev liblzma-dev libreadline-dev
  Homebrew:          sdl2 sdl2_mixer sdl2_net libevent xz
`

func main() {
	record.Compile()
	fs := flag.NewFlagSet("realworld", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	dir := fs.String("dir", "", "")
	cc := fs.String("cc", defaultCC, "")
	only := fs.String("only", "", "")
	out := fs.String("out", "", "")
	now := fs.Bool("now", false, "")
	verbose := fs.Bool("v", false, "")
	fs.Parse(os.Args[1:])
	if *dir == "" {
		cache, err := os.UserCacheDir()
		check(err)
		*dir = filepath.Join(cache, "hotcraft-realworld")
	}
	abs, err := filepath.Abs(*dir)
	check(err)
	check(os.MkdirAll(abs, 0o755))
	t := &tool{dir: abs, cc: *cc, now: *now, verbose: *verbose, only: fs.Args()}
	root, err := exec.Command("go", "env", "GOMOD").Output()
	check(err)
	t.root = filepath.Dir(strings.TrimSpace(string(root)))
	t.hcc = filepath.Join(abs, "hcc")
	build := exec.Command("go", "build", "-o", t.hcc, "./cmd/hcc")
	build.Dir, build.Stderr = t.root, os.Stderr
	check(build.Run())

	var names []string
	if *only != "" {
		names = strings.Split(*only, ",")
	}
	var done []*result
	for _, p := range programs {
		if names != nil && !slices.Contains(names, p.name) {
			continue
		}
		r, err := t.try(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", p.name, err)
			r = &result{program: p, failed: err.Error()}
		}
		done = append(done, r)
		fmt.Print(r.line())
	}
	if *out != "" {
		check(os.WriteFile(*out, []byte(t.markdown(done)), 0o644))
	}
	for _, r := range done {
		if r.failed != "" || r.wrong() > 0 || r.share() < 0.8 {
			os.Exit(1)
		}
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
