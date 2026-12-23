// Command hotcraft runs a C or C++ program and patches it on every save.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

const usage = `hotcraft runs a C or C++ program and patches it on every save.

  hotcraft run [-p DIR] [-log FILE] [-v] -- PROGRAM [ARGS...]

  -p DIR     the folder with compile_commands.json (default: the program's folder)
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
	code, err := run(*db, *verbose, fs.Args())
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

func run(db string, verbose bool, args []string) (int, error) {
	exe, err := exec.LookPath(args[0])
	if err != nil {
		return 0, err
	}
	if db == "" {
		db = filepath.Dir(exe)
	}
	s, err := session.Prepare(db, exe)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	// Ctrl-C reaches the program too; hotcraft ends when it does. Ignoring
	// the signal instead would make the program ignore it as well.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, syscall.SIGHUP)
	seen := stamps(s.Files())
	if verbose {
		s.Notice = func(text string) { say("·", "%s", text) }
	}
	if err := s.Start(append([]string{exe}, args[1:]...)); err != nil {
		if s.Cmd != nil && s.Cmd.Process != nil {
			s.Cmd.Process.Kill()
			s.Cmd.Wait()
		}
		return 0, err
	}
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()
	say("●", "watching %d files · pid %d", len(seen), s.Conn.PID)

	told := false
	var noticed time.Time // when a save was first seen
	var last *session.Result
	var check time.Time // when to see what still runs old code
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					say("✗", "the program was stopped by %v", ws.Signal())
					return 128 + int(ws.Signal()), nil
				}
				return ee.ExitCode(), nil
			}
			return 0, err
		case sig := <-term:
			s.Cmd.Process.Signal(sig)
		case <-tick.C:
			now := stamps(s.Files())
			changed := diff(seen, now)
			if len(changed) == 0 {
				if last != nil && time.Now().After(check) {
					if names := s.Running(last); len(names) > 0 && len(done) == 0 {
						say("·", "still running its old code: %s. It gets the new code when it is called again", list(names, verbose))
					}
					last = nil
				}
				continue
			}
			// Wait until the editor has finished writing. Many empty the file
			// first, and the text can take a while to follow.
			t0 := time.Now()
			if noticed.IsZero() {
				noticed = t0
			}
			for {
				time.Sleep(10 * time.Millisecond)
				again := stamps(s.Files())
				if len(diff(now, again)) == 0 && (!emptied(changed, again) || time.Since(t0) > time.Second) {
					break
				}
				now = again
				changed = diff(seen, now)
			}
			t0 = time.Now()
			waited := t0.Sub(noticed)
			r, err := s.Patch(changed, func() bool { return len(diff(now, stamps(s.Files()))) == 0 })
			if errors.Is(err, session.ErrStale) {
				continue // it still differs from what was seen, so the next tick starts over
			}
			seen, noticed = now, time.Time{}
			took := time.Since(t0)
			if err != nil && len(done) == 0 && !expected(err) {
				// If the program just ended, that is why.
				select {
				case e := <-done:
					done <- e
				case <-time.After(300 * time.Millisecond):
				}
			}
			if len(done) > 0 {
				continue
			}
			report(r, err, waited, took, verbose)
			if r != nil && len(r.Patched) > 0 {
				last, check = r, time.Now().Add(time.Second)
			}
			if r != nil && r.Signals != "" && !told {
				told = true
				say("·", "pausing threads with signals (%s): after a patch, waiting calls such as poll may return early", r.Signals)
			}
			for f, st := range stamps(s.Files()) { // headers may be new
				if _, ok := seen[f]; !ok {
					seen[f] = st
				}
			}
		}
	}
}

// expected reports whether a save failed for a reason that is in the source.
func expected(err error) bool {
	var re *link.Restart
	var ce *session.CompileError
	return errors.As(err, &re) || errors.As(err, &ce)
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
