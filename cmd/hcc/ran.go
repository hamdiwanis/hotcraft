package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// calm is how long the program is left alone, to see what runs all the time.
const calm = time.Second

// turn says which recording a request means. The last one to start wins.
type turn struct {
	ID int `json:"id"`
}

var errTakenOver = errors.New("another hcc ran has taken over")

// watchCalls starts to watch what runs. The answer comes when the program was
// left alone long enough.
func (r *runner) watchCalls(c *control.Call) {
	r.calmed(errTakenOver)
	err := errNotRunning
	if r.building {
		err = errors.New("a build is under way, and the program restarts after it")
	} else if r.alive {
		r.wait(func() {
			r.s.Ran() // of one that nobody ended
			_, err = r.s.Watch()
		})
	}
	if err != nil {
		c.Answer(nil, retry(err))
		return
	}
	r.turn.ID++
	r.asked, r.calm = c, time.After(calm)
}

var errNotRunning = errors.New("the program isn't running")

func (r *runner) calmed(err error) {
	if r.asked == nil {
		return
	}
	if err == nil && !r.alive {
		err = errNotRunning
	} else if err == nil {
		r.wait(func() { err = r.s.Quiet() })
	}
	r.asked.Answer(r.turn, retry(err))
	r.asked, r.calm = nil, nil
}

// ran stops watching. Editors get the functions too.
func (r *runner) ran(q control.Request) (e control.Event, err error) {
	var t turn
	if err := q.Args(&t); err != nil {
		return e, err
	}
	if t.ID != 0 && t != r.turn {
		return e, errTakenOver
	}
	r.calmed(nil)
	if !r.alive {
		return e, errNotRunning
	}
	var res *session.Ran
	if r.wait(func() { res, err = r.s.Ran() }); err != nil {
		return e, err
	}
	e = control.Event{Event: "ran", Idle: res.Idle, Unsure: missing(res)}.Stamp()
	for _, f := range res.Functions {
		e.Ran = append(e.Ran, control.Function{Name: f.Name, File: f.File, Line: f.Line, Count: f.Calls})
	}
	r.control.Emit(e)
	return e, nil
}

// missing says why functions that ran may not be listed.
func missing(r *session.Ran) string {
	var lines []string
	if r.Cut {
		lines = append(lines, "a save ended it early; what ran after the save isn't listed")
	}
	if len(r.Blind) > 0 {
		lines = append(lines, "hcc can't see whether these ran: "+list(r.Blind, false))
	}
	if len(r.Unknown) > 0 {
		var names []string
		for _, f := range r.Unknown {
			names = append(names, here(f))
		}
		lines = append(lines, "hcc doesn't know how these are compiled, so what ran in them isn't listed: "+list(names, false))
	}
	if len(r.Late) > 0 {
		lines = append(lines, "loaded meanwhile, so what ran in them isn't listed: "+list(r.Late, false))
	}
	if r.Unfit != nil {
		lines = append(lines, built(r.Unfit)+". Functions that the compiler copied into their callers aren't listed")
	}
	return strings.Join(lines, "\n")
}

func askRan(args []string) error {
	fs := flag.NewFlagSet("ran", flag.ContinueOnError)
	pid := fs.Int("pid", 0, "")
	seconds := fs.Float64("seconds", 0, "")
	edit := fs.Bool("edit", false, "")
	onlyFlags(fs, args)
	if *seconds < 0 {
		mistake("-seconds can't be less than 0")
	}
	s, err := choose(*pid)
	if err != nil {
		return err
	}
	say("›", "leave the program alone for a moment")
	var t turn
	if err := s.Call("ran-start", nil, &t, 0); err != nil {
		return err
	}
	intr := make(chan os.Signal, 1)
	signal.Notify(intr, os.Interrupt)
	in := &typed{r: bufio.NewReader(os.Stdin)}
	var end <-chan time.Time
	if *seconds > 0 {
		end = time.After(time.Duration(*seconds * float64(time.Second)))
		say("●", "now use the program, for %v s", *seconds)
	} else {
		say("●", "now use the program, then press Enter here")
	}
	for enter := in.line(); ; {
		select {
		case _, ok := <-enter:
			if !ok && end != nil {
				enter = nil // there is no terminal
				continue
			}
			in.next = nil
		case <-end:
		case <-intr:
		}
		break
	}
	signal.Stop(intr)
	var e control.Event
	if err := s.Call("ran-stop", map[string]any{"id": t.ID}, &e, 0); err != nil {
		return err
	}
	dir, _ := os.Getwd()
	printRan(os.Stdout, dir, e.Ran, *edit)
	switch none := len(e.Ran) == 0; {
	case none && e.Idle == 0:
		say("·", "none of the program's functions ran")
	case none:
		say("·", "nothing ran but %s", steady(e.Idle))
	case e.Idle > 0:
		say("·", "left out %s", steady(e.Idle))
	}
	if e.Unsure != "" {
		say("!", "%s", e.Unsure)
	}
	if !*edit || len(e.Ran) == 0 {
		return nil
	}
	fmt.Fprint(os.Stderr, "hcc › edit which one? ")
	answer := strings.TrimSpace(<-in.line())
	if answer == "" {
		return nil
	}
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(e.Ran) {
		return fmt.Errorf("%q isn't a number from 1 to %d", answer, len(e.Ran))
	}
	f := e.Ran[n-1]
	return editor(f.File, f.Line).Run()
}

func steady(functions int) string {
	if functions == 1 {
		return "the one function that runs all the time"
	}
	return fmt.Sprintf("the %d functions that run all the time", functions)
}

// typed reads one line at a time, so that nothing reads along with an editor.
type typed struct {
	r    *bufio.Reader
	next chan string
}

func (t *typed) line() <-chan string {
	if t.next == nil {
		c := make(chan string, 1)
		t.next = c
		go func() {
			if s, _ := t.r.ReadString('\n'); s != "" {
				c <- s
			}
			close(c)
		}()
	}
	return t.next
}

// printRan lists functions the way compilers list mistakes, which terminals
// and editors know how to jump to. Files under dir are named from there.
func printRan(w io.Writer, dir string, fs []control.Function, numbered bool) {
	for i, f := range fs {
		if numbered {
			fmt.Fprintf(w, "%3d  ", i+1)
		}
		file := f.File
		if rel, err := filepath.Rel(dir, file); err == nil && filepath.IsLocal(rel) {
			file = rel
		}
		times := ""
		if f.Count > 1 {
			times = fmt.Sprintf(" ×%d", f.Count)
		}
		fmt.Fprintln(w, printable(fmt.Sprintf("%s:%d: %s%s", file, f.Line, f.Name, times)))
	}
}

// editor returns the command that opens a file at a line in the user's editor.
func editor(file string, line int) *exec.Cmd {
	set := "vi"
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if s := strings.TrimSpace(os.Getenv(v)); s != "" {
			set = s
			break
		}
	}
	at := fmt.Sprintf("%s:%d", file, line)
	args := []string{fmt.Sprintf("+%d", line), file}
	switch filepath.Base(strings.Fields(set)[0]) {
	case "code", "code-insiders", "codium", "cursor", "windsurf":
		args = []string{"-g", at}
	case "subl", "zed", "hx", "helix":
		args = []string{at}
	}
	cmd := exec.Command("sh", append([]string{"-c", set + ` "$@"`, "sh"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}
