// Command hcc is hotcraft. It runs a C or C++ program and patches it on every save.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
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
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50) // it keeps what it read of every file, and the default lets that much garbage pile up
	}
	command, args := "help", []string(nil)
	if len(os.Args) > 1 {
		command, args = os.Args[1], os.Args[2:]
	}
	if slices.Contains([]string{"help", "-h", "-help", "--help"}, command) {
		if len(args) == 0 || args[0] == "help" {
			fmt.Print(overview())
			return
		}
		command, args = args[0], []string{"-h"}
	}
	if client := clients[command]; client != nil {
		if err := client(args); err != nil {
			say("✗", "%v", err)
			os.Exit(1)
		}
		return
	}
	switch command {
	case "run", "attach", "doctor", "report":
	case "test":
		r, err := prepareTest(args)
		finish(r, err)
	case "try":
		r, err := prepareTry(args)
		finish(r, err)
	case "version", "-version", "--version":
		onlyFlags(flag.NewFlagSet("version", flag.ContinueOnError), args)
		fmt.Println("hcc", versionText())
		return
	default:
		if strings.HasPrefix(command, "-") {
			mistake("the command comes first, and then its options, such as hcc run %s; hcc help lists the commands", command)
		}
		mistake("there is no command %q; hcc help lists them", command)
	}
	attaching := command == "attach"
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	db := fs.String("p", "", "")
	verbose := fs.Bool("v", false, "")
	log := fs.String("log", "", "")
	build, exe, children := new(string), new(string), new(bool)
	if !attaching {
		children = fs.Bool("children", false, "")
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
	readFlags(fs, args)
	r := &runner{db: *db, command: *build, verbose: *verbose, exe: *exe, args: fs.Args(), informer: informer{command: *onPatch, notify: *notify}, hold: hold{on: *manual}, and: and}
	if n := len(args) - fs.NArg(); fs.NArg() > 0 && (n == 0 || args[n-1] != "--") {
		r.given = fs.Args()[1:]
	}
	if attaching {
		pid, err := strconv.Atoi(fs.Arg(0))
		if fs.NArg() == 0 {
			mistake("which program? Give its process number: hcc attach PID")
		} else if err != nil || pid <= 0 {
			mistake("%q isn't a process number", fs.Arg(0))
		} else if fs.NArg() > 1 {
			mistake("hcc attach takes one process number, and options only before it")
		}
		r.pid = pid
	}
	err := r.configure(fs, log)
	r.settings.Children = !attaching && (r.settings.Children || *children)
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
		mistake("which program? hcc run -build CMD -- ./app, or \"program\" in hotcraft.json")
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
		h.tell(e, "↻", "not patched, %s\n%s", h.advice(re), strings.Join(re.Reasons, "\n"))
		return
	case errors.As(err, &ce) && ce.Slow:
		h.tell(e, "✗", "%s", ce.Output)
		return
	case errors.As(err, &ce):
		h.tell(e, "✗", "compile error\n%s", ce.Output)
		if f := h.recipe(changed); f != "" {
			h.say("·", "%s was saved after the last build. If the change needs that, %s", f, h.anew())
		}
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
		h.tell(e, "↻", "%s", h.stays(r))
	case len(r.Moved) > 0:
		h.tell(e, "✓", "moved %s to the new code · %dms", loops(r.Moved, false, h.verbose), took.Milliseconds())
	case len(r.Set) > 0:
		h.tell(e, "✓", "%s · %dms", set(r), took.Milliseconds())
	case len(notes) > 0:
		h.tell(e, "·", "%s", notes[0])
		notes = notes[1:]
	default:
		h.tell(e, "·", "no function changed")
	}
	if w := h.unsure(r); w != "" {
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
		} else if len(r.Whole) > 0 {
			how = fmt.Sprintf(" (%s)", strings.Join(r.Whole, ", "))
		} else if len(r.Parts) > 0 {
			var names []string
			for _, f := range r.Parts {
				names = append(names, filepath.Base(f))
			}
			how = fmt.Sprintf(" (only the part of %s)", strings.Join(names, ", "))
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
	if len(r.Set) > 0 && len(r.Patched)+len(r.Moved) > 0 {
		notes = append([]string{set(r)}, notes...)
	}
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

func set(r *session.Result) string {
	if len(r.Set) == 1 {
		return r.Set[0] + " has its new initial value now"
	}
	return strings.Join(r.Set, ", ") + " have their new initial values now"
}

func (h *runner) fills(r *session.Result) {
	for _, text := range r.Filling {
		h.say("!", "%s", text)
	}
}

// unsure says which part of a patch has no effect, or "".
func (h *runner) unsure(r *session.Result) string {
	text := strings.TrimSpace(behind(r) + "\n" + left(r.Left))
	if len(r.Begun) > 0 {
		text = strings.TrimSpace("coroutines that began before go on in their old code until they end: " + list(r.Begun, h.verbose) + "\n" + text)
	}
	if r.Stays != "" && len(r.Patched) > 0 {
		text = strings.TrimSpace(h.stays(r) + "\n" + text)
	}
	return text
}

// left says which removed functions may go on.
func left(all []session.Left) string {
	var lines []string
	for _, l := range all {
		may := "it may still run as it was"
		if len(l.Funcs) > 1 {
			may = "they may still run as they were"
		}
		lines = append(lines, fmt.Sprintf("%s has no code for %s any more, but %s", filepath.Base(l.Source), list(l.Funcs, false), may))
	}
	return strings.Join(lines, "\n")
}

func (h *runner) stays(r *session.Result) string {
	if errors.As(r.Why, new(*session.Debugger)) {
		return fmt.Sprintf("%s keeps its old code for now: %v", r.Stays, r.Why)
	}
	return fmt.Sprintf("%s keeps its old code, because it runs until the program ends and can't go on in the new one (%v); %s", r.Stays, r.Why, h.anew())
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

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprint(n, " ", what)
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

const moment = 200 * time.Millisecond

// unsure returns how long to wait for more: many editors empty a file before they
// write it, or delete it for a moment.
func unsure(changed map[string]bool, now map[string]string) (wait time.Duration) {
	for f := range changed {
		if strings.HasPrefix(now[f], "0 ") {
			return time.Second
		} else if now[f] == watch.Gone && justDeleted(f) {
			wait = moment
		}
	}
	return wait
}

func justDeleted(file string) bool {
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		if fi, err := os.Stat(dir); err == nil {
			return time.Since(fi.ModTime()) < moment
		}
	}
}

// diff returns which files of a are different in b. A stamp of "" in a is of a file
// that still has to be handled.
func diff(a, b map[string]string) map[string]bool {
	out := map[string]bool{}
	for f, s := range b {
		if old, ok := a[f]; ok && old != s && s != "" {
			out[f] = true
		}
	}
	return out
}
