// Command hotcraft runs a C or C++ program and patches it on every save.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

const usage = `hotcraft runs a C or C++ program and patches it on every save.

  hotcraft run [-p DIR] [-build CMD] [-log FILE] [-v] -- PROGRAM [ARGS...]

  -p DIR     the folder with compile_commands.json (default: the program's folder)
  -build CMD the command that builds the program, such as "cmake --build build".
             hotcraft runs it at the start, and when a change can't be patched
             or the program crashed: then it starts the new build
  -log FILE  write hotcraft's messages to a file, for a program that uses the
             whole terminal; read them in another one with tail -f FILE
  -v         print timings
`

// messages is where say writes.
var messages io.Writer = os.Stderr

func main() {
	if len(os.Args) < 2 || os.Args[1] != "run" {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	db := fs.String("p", "", "")
	verbose := fs.Bool("v", false, "")
	log := fs.String("log", "", "")
	command := fs.String("build", "", "")
	fs.Parse(os.Args[2:])
	if fs.NArg() == 0 {
		fs.Usage()
		os.Exit(2)
	}
	if *log != "" {
		f, err := os.Create(*log)
		if err != nil {
			say("✗", "%v", err)
			os.Exit(1)
		}
		messages = f
	}
	r := &runner{db: *db, command: *command, verbose: *verbose, args: fs.Args()}
	code, err := r.run()
	if err != nil {
		say("✗", "%v", err)
		if messages != os.Stderr {
			fmt.Fprintf(os.Stderr, "hotcraft ✗ %v\n", err)
		}
		os.Exit(1)
	}
	os.Exit(code)
}

func say(mark, format string, args ...any) {
	text := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", "\n           ")
	fmt.Fprintf(messages, "hotcraft %s %s\n", mark, text)
}

func report(r *session.Result, err error, waited, took time.Duration, verbose bool) {
	var re *link.Restart
	var ce *session.CompileError
	switch {
	case errors.As(err, &re):
		say("↻", "not patched: build and start the program again\n%s", strings.Join(re.Reasons, "\n"))
		return
	case errors.As(err, &ce):
		say("✗", "compile error\n%s", ce.Output)
		return
	case err != nil:
		say("✗", "%v", err)
		return
	}
	if len(r.Patched) == 0 {
		say("·", "no function changed")
	} else {
		say("✓", "patched %s · %dms", list(r.Patched, verbose), took.Milliseconds())
	}
	if r.Unfit != nil && len(r.Unfit.Optimised) > 0 {
		say("!", "%s, so the program may still use old code", built(r.Unfit, false))
	}
	if len(r.Kept) > 0 {
		say("·", "kept the current value of %s; the new initial value applies after a restart", strings.Join(r.Kept, ", "))
	}
	if verbose {
		how := ""
		if r.Fast > 0 {
			how = fmt.Sprintf(" (%d of %d with precompiled headers)", r.Fast, r.Sources)
		}
		say("·", "waited %v for the save, compile %v%s, link %v, load %v, program stopped for %v", waited.Round(time.Millisecond), r.Compile.Round(time.Millisecond), how, r.Link.Round(10*time.Microsecond), r.Load.Round(10*time.Microsecond), r.Stopped.Round(time.Microsecond))
	}
}

// list names functions. Without -v it leaves out their parameters, and all
// but the first few.
func list(names []string, verbose bool) string {
	if verbose {
		return strings.Join(names, ", ")
	}
	var out []string
	for _, n := range names {
		if n = short(n); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if n := len(out); n > 5 {
		out = append(out[:4], fmt.Sprintf("%d more", n-4))
	}
	return strings.Join(out, ", ")
}

// short drops the parameters from a C++ function's name.
func short(name string) string {
	s := strings.TrimSuffix(name, " const")
	if !strings.HasSuffix(s, ")") {
		return name
	}
	depth := 0
	for i := len(s) - 1; i > 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			if depth--; depth == 0 {
				switch base := s[:i]; {
				case strings.HasSuffix(base, "operator()"):
					return base
				case strings.HasSuffix(base, "operator"):
					return s
				default:
					return base + "()"
				}
			}
		}
	}
	return name
}

func stamps(files []string) map[string]string {
	out := make(map[string]string, len(files))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			out[f] = fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
		} else {
			out[f] = ""
		}
	}
	return out
}

func emptied(changed map[string]bool, now map[string]string) bool {
	for f := range changed {
		if strings.HasPrefix(now[f], "0 ") {
			return true
		}
	}
	return false
}

func diff(a, b map[string]string) map[string]bool {
	out := map[string]bool{}
	for f, s := range b {
		if old, ok := a[f]; ok && old != s && s != "" {
			out[f] = true
		}
	}
	return out
}
