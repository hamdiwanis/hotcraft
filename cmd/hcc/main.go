// Command hcc is hotcraft. It runs a C or C++ program and patches it on every save.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/record"
	"github.com/hamdiwanis/hotcraft/internal/session"
	"github.com/hamdiwanis/hotcraft/internal/watch"
)

const usage = `hcc runs a C or C++ program and patches it on every save.

  hcc run [-p DIR] [-build CMD] [-exe FILE] [-manual] [-log FILE] [-v]
          [-notify] [-on-patch CMD] [-and "PROGRAM ARGS..."]...
          [-- PROGRAM [ARGS...]]
  hcc attach [-p DIR] [-manual] [-log FILE] [-v] [-notify] [-on-patch CMD] PID
  hcc test [-p DIR] [-target NAME] [-n] [-manual] [-log FILE] [-v] FILE
           [-- ARGS...]
  hcc status [-pid N] [-json]
  hcc restart [-pid N]
  hcc retry [-pid N]
  hcc skip [-pid N]
  hcc patch [-pid N]
  hcc pause [-pid N]
  hcc resume [-pid N]
  hcc ran [-seconds N] [-edit] [-pid N]
  hcc doctor [the same as for hcc run]
  hcc report [the same as for hcc run]
  hcc try [NAME] [-dir DIR] [-log FILE] [-v]
  hcc watch [DIR...]
  hcc mcp
  hcc version
  hcc deoptimize [-pid N] FILE
  hcc optimize [-pid N] FILE

  -p DIR     the folder with compile_commands.json (default: the program's
             folder, or for a test the nearest one above it). Without that
             file, hcc run learns the commands from -build
  -build CMD the command that builds the program, such as "cmake --build build".
             hcc runs it at the start. When a change can't be patched or a
             crash can't be fixed, hcc restarts the program, and builds only
             if it has to
  -exe FILE  the program to edit, if PROGRAM is a script or another command
             that starts it
  -manual    start paused, see below
  -log FILE  write hcc's messages to a file, for a program that uses the
             whole terminal; read them in another one with tail -f FILE
  -v         print timings and compile commands
  -notify    show on the desktop what a save led to
  -on-patch CMD
             run a command after every save that was patched, was refused or
             didn't compile, after every restart, and when patched functions
             haven't run. HOTCRAFT_RESULT has "patched", "refused", "error",
             "restarted" or "not_run"
  -and "PROGRAM ARGS..."
             run this program too, such as a client next to its server. A save
             goes to all that contain the file, or to none of them. -exe is
             about the first program

hcc attach does the same for a program that is already running, without a
restart. When hcc ends, the program goes on with the code it has.

A file called hotcraft.json can hold the program and these options, and more.
Then hcc run alone starts the program. See docs/settings.md.

test builds the program of one test from only the files that the test needs,
and runs it. It works with Ninja and with CMake's Makefiles.

  FILE         the source of the test
  -target NAME the program to build, if FILE is part of several
  -n           build it, but don't run it

From another terminal, status shows what runs and what is patched, and restart
starts the program again with everything you saved. Ctrl-\ in hcc's own terminal
does that too. A program that hcc has attached to isn't restarted.

After a crash the program waits, and goes on when you save the fix. retry goes on
without a save, and skip leaves the function that crashed: it returns 0.

In an optimised program, deoptimize gives a source file code that a debugger can
follow, and optimize puts it back.

After pause, or with -manual, saves wait, and hcc doesn't restart the program by
itself either. patch brings in all that was saved as one patch, and says what came
of it. resume goes back to a patch with every save.

ran lists which of the program's functions run while you do something in it,
such as press a button. It leaves out those that run all the time.

  -seconds N watch for N seconds, instead of until you press Enter
  -edit      open one of the functions in $VISUAL or $EDITOR

  -pid N     the program to use, if several run under hcc

doctor checks what decides whether hcc works here, and says how to repair what
doesn't. report writes that, the versions of your tools and hcc's messages into
a file, for a bug report. It sends nothing.

try fetches, builds and starts a well-known program, ready to edit. Without a
name it lists them.

For editors, watch prints what happens in every running hcc, one JSON object per
line, until it is stopped. With folders, only programs from there count.
docs/protocol.md describes it.

For coding agents, mcp is a server for the Model Context Protocol on standard
input and output. An agent can patch, get the result of a save, restart, and read
what the program prints. docs/protocol.md says how to set it up.
`

// heard gets what say says.
var heard struct {
	sync.Mutex
	by map[*runner]bool
}

func hear(r *runner) (undo func()) {
	heard.Lock()
	defer heard.Unlock()
	if heard.by == nil {
		heard.by = map[*runner]bool{}
	}
	heard.by[r] = true
	return func() {
		heard.Lock()
		defer heard.Unlock()
		delete(heard.by, r)
	}
}

// messages is where say writes.
var messages io.Writer = os.Stderr

func main() {
	record.Compile()
	if len(os.Args) > 1 && clients[os.Args[1]] != nil {
		if err := clients[os.Args[1]](os.Args[2:]); err != nil {
			say("✗", "%v", err)
			os.Exit(1)
		}
		return
	}
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch command {
	case "run", "attach", "doctor", "report":
	case "test":
		r, err := prepareTest(os.Args[2:])
		finish(r, err)
	case "try":
		r, err := prepareTry(os.Args[2:])
		finish(r, err)
	case "version", "-version", "--version":
		fmt.Println("hcc", versionText())
		return
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	attaching := command == "attach"
	fs := flag.NewFlagSet(command, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	db := fs.String("p", "", "")
	verbose := fs.Bool("v", false, "")
	log := fs.String("log", "", "")
	build, exe := new(string), new(string)
	if !attaching {
		build, exe = fs.String("build", "", ""), fs.String("exe", "", "")
	}
	onPatch := fs.String("on-patch", "", "")
	notify := fs.Bool("notify", false, "")
	manual := fs.Bool("manual", false, "")
	var and [][]string
	if !attaching {
		fs.Func("and", "", func(s string) error {
			args, err := compdb.Split(s)
			if err == nil && len(args) == 0 {
				err = errors.New("it is empty")
			}
			and = append(and, args)
			return err
		})
	}
	fs.Parse(os.Args[2:])
	r := &runner{db: *db, command: *build, verbose: *verbose, exe: *exe, args: fs.Args(), informer: informer{command: *onPatch, notify: *notify}, hold: hold{on: *manual}, and: and}
	if attaching {
		pid, err := strconv.Atoi(fs.Arg(0))
		if fs.NArg() != 1 || err != nil || pid <= 0 {
			fs.Usage()
			os.Exit(2)
		}
		r.pid = pid
	}
	err := r.configure(fs, log)
	switch {
	case err != nil:
	case command == "doctor":
		messages = os.Stdout
		code := 0
		for _, r := range r.all() {
			code = max(code, (&doctor{runner: r}).examine())
		}
		os.Exit(code)
	case command == "report":
		if err := r.writeReport(); err != nil {
			say("✗", "%v", err)
			os.Exit(1)
		}
		return
	}
	if err == nil && len(r.args) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	logTo(*log)
	finish(r, err)
}

// all returns a runner for each program.
func (r *runner) all() []*runner {
	all := []*runner{r}
	for _, args := range r.and {
		o := *r
		o.exe, o.args = "", args
		all = append(all, &o)
	}
	return all
}

func logTo(path string) {
	if path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		say("✗", "%v", err)
		os.Exit(1)
	}
	messages = f
}

func finish(r *runner, err error) {
	code := 0
	switch {
	case err != nil:
	case len(r.and) > 0:
		code, err = newTeam(r.all()).run()
	default:
		code, err = r.run()
	}
	var e ended
	if errors.As(err, &e) {
		code = e.code
	} else if err != nil {
		say("✗", "%v", err)
		if messages != os.Stderr {
			utter(os.Stderr, fmt.Sprintf("hcc ✗ %s\n", printable(err.Error())))
		}
		os.Exit(1)
	}
	os.Exit(code)
}

func say(mark, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	write(mark, text)
	heard.Lock()
	defer heard.Unlock()
	for r := range heard.by {
		r.heard(mark, text)
	}
}

func write(mark, text string) {
	line := fmt.Sprintf("hcc %s %s\n", mark, strings.ReplaceAll(printable(text), "\n", "\n      "))
	utter(messages, line)
	if kept != nil {
		fmt.Fprint(kept, time.Now().Format("15:04:05.000 ")+line)
	}
}

func (h *runner) report(r *session.Result, err error, changed map[string]bool, waited, took time.Duration) {
	e := h.outcome(r, err, changed, took)
	var re *link.Restart
	var ce *session.CompileError
	var held *session.Held
	switch {
	case errors.As(err, &held):
		h.tell(e, "✗", "not patched: %v", held)
		return
	case errors.As(err, &re):
		h.tell(e, "↻", "not patched: build and start the program again\n%s", strings.Join(re.Reasons, "\n"))
		return
	case errors.As(err, &ce) && ce.Slow:
		h.tell(e, "✗", "%s", ce.Output)
		return
	case errors.As(err, &ce):
		h.tell(e, "✗", "compile error\n%s", ce.Output)
		return
	case err != nil:
		h.tell(e, "✗", "%v", err)
		return
	}
	notes := h.notes(r)
	switch {
	case len(r.Patched) > 0:
		h.tell(e, "✓", "patched %s%s%s · %dms", list(r.Patched, h.verbose), h.moved(r), also(r), took.Milliseconds())
	case r.Stays != "":
		h.tell(e, "↻", "%s", again(r))
	case len(r.Moved) > 0:
		h.tell(e, "✓", "moved %s to the new code · %dms", loops(r.Moved, false, h.verbose), took.Milliseconds())
	case len(notes) > 0:
		h.tell(e, "·", "%s", notes[0])
		notes = notes[1:]
	default:
		h.tell(e, "·", "no function changed")
	}
	if w := unsure(r); w != "" {
		h.say("!", "%s", w)
	}
	h.fills(r)
	for _, n := range notes {
		h.say("·", "%s", n)
	}
	h.keeps(r)
	if h.verbose {
		how := ""
		if r.Again > 0 {
			how = fmt.Sprintf(" (%d of %d done before)", r.Again, r.Sources)
		} else if r.Fast > 0 {
			how = fmt.Sprintf(" (%d of %d with precompiled headers)", r.Fast, r.Sources)
		}
		h.say("·", "waited %v for the save, compile %v%s, link %v, load %v, program stopped for %v", waited.Round(time.Millisecond), r.Compile.Round(time.Millisecond), how, r.Link.Round(10*time.Microsecond), r.Load.Round(10*time.Microsecond), r.Stopped.Round(time.Microsecond))
		for _, why := range h.s.Untold() {
			h.say("·", "%s", why)
		}
	}
}

// keeps says when new initial values apply. A restart without a build can only
// bring those of the program itself.
func (h *runner) keeps(r *session.Result) {
	say := func(names []string, then string) {
		if len(names) > 0 {
			h.say("·", "kept the current value of %s; the new initial value applies after %s", strings.Join(names, ", "), then)
		}
	}
	if h.command != "" {
		say(r.Kept, "a restart")
		return
	}
	say(slices.DeleteFunc(slices.Clone(r.Kept), func(n string) bool { return slices.Contains(r.Old, n) }), "a restart")
	say(r.Old, "a build and a restart")
}

func (h *runner) moved(r *session.Result) string {
	if len(r.Moved) == 0 {
		return ""
	}
	return fmt.Sprintf(", and moved %s to the new code", loops(r.Moved, len(r.Patched) == 1, h.verbose))
}

func (h *runner) notes(r *session.Result) []string {
	notes := append(h.newFiles(r), r.Notes...)
	if len(r.Away) > 0 {
		notes = append(notes, fmt.Sprintf("not in the running program now: %s. The changes go live when it loads a library made from it", files(r.Away, 0, false)))
	}
	if len(r.Later) > 0 {
		notes = append(notes, "the new initial value of "+strings.Join(r.Later, ", ")+" needs a build")
	}
	if len(r.Fresh) > 0 {
		notes = append([]string{"set up the new " + strings.Join(r.Fresh, ", ")}, notes...)
	}
	return notes
}

func (h *runner) fills(r *session.Result) {
	for _, text := range r.Filling {
		h.say("!", "%s", text)
	}
}

// unsure says which part of a patch has no effect, or "".
func unsure(r *session.Result) string {
	text := strings.TrimSpace(behind(r) + "\n" + left(r.Left))
	if r.Stays != "" && len(r.Patched) > 0 {
		text = strings.TrimSpace(again(r) + "\n" + text)
	}
	return text
}

// left says which functions of older saves may go on with old values.
func left(all []session.Left) string {
	var lines []string
	for _, l := range all {
		is, value := "is", "value"
		if len(l.Funcs) > 1 {
			is = "are"
		}
		if len(l.Of) > 1 {
			value = "values"
		}
		away := is + " gone from"
		if l.Unused {
			away = is + "n't used any more in"
		}
		lines = append(lines, fmt.Sprintf("%s %s %s, but may still run with the old %s of %s", list(l.Funcs, false), away, filepath.Base(l.Source), value, list(l.Of, false)))
	}
	return strings.Join(lines, "\n")
}

func again(r *session.Result) string {
	if errors.As(r.Why, new(*session.Debugger)) {
		return fmt.Sprintf("%s keeps its old code for now: %v", r.Stays, r.Why)
	}
	return fmt.Sprintf("%s keeps its old code, because it runs until the program ends and can't go on in the new one (%v): build and start the program again", r.Stays, r.Why)
}

// loops names the running loops of functions. If only one function was
// mentioned, it's clear whose loop it is.
func loops(names []string, clear, verbose bool) string {
	switch {
	case clear:
		return "its running loop"
	case len(names) == 1:
		return "the running loop of " + list(names, verbose)
	}
	return "the running loops of " + list(names, verbose)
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

var watched = sync.OnceValue(func() *watch.Files {
	return watch.New(func(text string) { say("!", "%s", text) })
})

func stamps(files []string) map[string]string { return watched().Stamps(files) }

func fresh(files []string) map[string]string { return watched().Fresh(files) }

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
