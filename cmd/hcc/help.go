package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/try"
)

type command struct{ name, args, does, more string }

const sameAsRun = "[the same as for hcc run]"

var help = []struct {
	title    string
	commands []command
}{
	{"To run a program", []command{
		{"run", "[OPTIONS] [-- PROGRAM [ARGS...]]", "start a program, and patch it on every save", `
A file called hotcraft.json can hold the program and these options, and more.
Then hcc run alone starts the program. See docs/settings.md.
`},
		{"attach", "[OPTIONS] PID", "do that for a program that is already running", `
PID is its process number. When hcc ends, the program goes on with the code it
has. hcc never restarts a program that it didn't start.
`},
		{"test", "[OPTIONS] FILE [-- ARGS...]", "build and run one test from only the files it needs", `
FILE is the source of the test. It works with Ninja and with CMake's Makefiles.
`},
		{"try", "NAME [OPTIONS]", "fetch, build and start a well-known program to edit", "\nNAME is one of these:\n\n" + programs()},
		{"doctor", sameAsRun, "check whether hcc works here, and how to repair it", ""},
		{"report", sameAsRun, "write a file for a bug report, and send nothing", ""},
		{"version", "", "show the version", ""},
	}},
	{"From another terminal, while it runs", []command{
		{"status", "[OPTIONS]", "show what runs and what is patched", ""},
		{"restart", "[-pid N]", `start it again with all you saved, as Ctrl-\ does`, `
Ctrl-\ is for hcc's own terminal. A program that hcc has attached to isn't
restarted.
`},
		{"pause", "[-pid N]", "let saves wait", `
hcc doesn't restart the program by itself either, until hcc resume.
`},
		{"patch", "[-pid N]", "bring in all that was saved as one patch", ""},
		{"resume", "[-pid N]", "patch on every save again", ""},
		{"retry", "[-pid N]", "after a crash, run the function again", `
A crashed program waits, and also goes on when you save the fix.
`},
		{"skip", "[-pid N]", "after a crash, leave the function: it returns 0", ""},
		{"ran", "[OPTIONS]", "list the functions that run while you do something", `
Do something in the program, such as press a button. The functions that run all
the time are left out.
`},
		{"deoptimize", "[-pid N] FILE", "give a source file code that a debugger can follow", ""},
		{"optimize", "[-pid N] FILE", "put its usual code back", ""},
	}},
	{"For editors and coding agents", []command{
		{"watch", "[DIR...]", "print what happens in every hcc, as JSON", `
One object per line, until it is stopped. With folders, only programs from there
count. docs/protocol.md describes it.
`},
		{"mcp", "", "serve the Model Context Protocol", `
It uses standard input and output. docs/protocol.md says how to set it up.
`},
	}},
}

var options = map[string]struct{ value, does string }{
	"p": {"DIR", `the folder with compile_commands.json (default: the program's
folder, or for a test the nearest one above it). Without that
file, hcc run learns the commands from -build`},
	"build": {"CMD", `the command that builds the program, such as
"cmake --build build". hcc runs it at the start. When a change
can't be patched or a crash can't be fixed, hcc restarts the
program, and builds only if it has to`},
	"exe": {"FILE", "the program to edit, if PROGRAM is a script that starts it"},
	"children": {"", `also edit the program where it starts itself again, such as a
server that starts its workers`},
	"manual": {"", "start paused: saves wait for hcc patch or hcc resume"},
	"log": {"FILE", `write hcc's messages to a file, for a program that uses the
whole terminal. Read them in another one with tail -f FILE`},
	"v":      {"", "print timings and compile commands"},
	"notify": {"", "show on the desktop what a save led to"},
	"on-patch": {"CMD", `run a command after every save and restart. HOTCRAFT_RESULT has
"patched", "refused", "error", "restarted", or "not_run" for
patched functions that haven't run`},
	"and": {`"PROGRAM ARGS..."`, `run this program too, such as a client next to its server. A
save goes to all that contain the file, or to none of them. It
can be there several times. -exe is about the first program`},
	"target":  {"NAME", "the program to build, if FILE is part of several"},
	"n":       {"", "build it, but don't run it"},
	"pid":     {"N", "the program to use, if several run under hcc"},
	"json":    {"", "print it for editors and scripts"},
	"seconds": {"N", "watch for N seconds, instead of until you press Enter"},
	"edit":    {"", "open one of the functions in $VISUAL or $EDITOR"},
	"dir": {"DIR", `where to put it (default: a folder with its name, right here).
The next time, hcc goes on with what is there`},
}

func programs() string {
	var b strings.Builder
	for _, p := range try.Programs {
		fmt.Fprintf(&b, "  %-9s  %s\n", p.Name, p.About)
	}
	return b.String()
}

func overview() string {
	var b strings.Builder
	b.WriteString("hcc runs a C or C++ program and patches it on every save:\n\n  hcc run -build \"cmake --build build\" -- build/app\n")
	for _, g := range help {
		fmt.Fprintf(&b, "\n%s:\n", g.title)
		for _, c := range g.commands {
			fmt.Fprintf(&b, "  %-10s  %s\n", c.name, c.does)
		}
	}
	b.WriteString("\nhcc help COMMAND says more about one, such as hcc help run.\n")
	return b.String()
}

func explain(fs *flag.FlagSet) string {
	var b strings.Builder
	for _, g := range help {
		for _, c := range g.commands {
			if c.name == fs.Name() {
				fmt.Fprintf(&b, "%s\n\n%s\n%s", strings.TrimSpace("hcc "+c.name+" "+c.args), c.does, c.more)
			}
		}
	}
	title := "\nOptions:\n"
	fs.VisitAll(func(f *flag.Flag) {
		o := options[f.Name]
		name := strings.TrimSpace("-" + f.Name + " " + o.value)
		if len(name) > 12 {
			name += "\n" + strings.Repeat(" ", 15)
		}
		fmt.Fprintf(&b, "%s  %-13s%s\n", title, name, strings.ReplaceAll(o.does, "\n", "\n"+strings.Repeat(" ", 15)))
		title = ""
	})
	return b.String()
}

func readFlags(fs *flag.FlagSet, args []string) {
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	if err == nil {
		return
	}
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(explain(fs))
		os.Exit(0)
	}
	if name, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: "); ok {
		mistake("hcc %s has no option %s; hcc help %[1]s shows what it has", fs.Name(), name)
	}
	if name, ok := strings.CutPrefix(err.Error(), "flag needs an argument: "); ok {
		mistake("%s needs a value; hcc help %s shows which", name, fs.Name())
	}
	mistake("%v", err)
}

func onlyFlags(fs *flag.FlagSet, args []string) {
	readFlags(fs, args)
	if fs.NArg() > 0 {
		mistake("hcc %s takes no %q", fs.Name(), fs.Arg(0))
	}
}

// mistake is for one on the command line.
func mistake(format string, args ...any) {
	say("✗", format, args...)
	os.Exit(2)
}
