package main

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

type informer struct {
	command string // of -on-patch
	folder  string // where it runs; empty for here
	notify  bool

	jobs chan job
	ctx  context.Context
}

type job struct {
	*exec.Cmd
	what string
}

var results = map[string]string{"patched": "Patched", "refused": "Not patched", "error": "Error", "restarted": "Restarted", "not_run": "Not run yet"}

// result is the key of results for an event, or empty.
func result(e control.Event) string {
	switch {
	case e.Event == "compile_error":
		return "error"
	case e.Event == "restarting" && len(e.Files) > 0: // because of a save
		return "refused"
	case e.Event == "watching" && e.Duration > 0: // not for the first time
		return "restarted"
	case results[e.Event] != "":
		return e.Event
	}
	return ""
}

// The commands run one after the other, and hcc doesn't wait for them.
func (i *informer) start() (stop func()) {
	if i.notify && notifier() == nil {
		i.notify = false
		say("!", "there are no notifications: this computer has neither notify-send nor osascript")
	}
	if i.command == "" && !i.notify {
		return func() {}
	}
	var cancel func()
	i.ctx, cancel = context.WithCancel(context.Background())
	i.jobs = make(chan job, 100)
	done := make(chan struct{})
	go func() {
		defer close(done)
		told := map[string]bool{}
		for j := range i.jobs {
			err := j.Run()
			if err == nil || i.ctx.Err() != nil {
				continue
			}
			if text := fmt.Sprintf("%s failed: %v", j.what, err); !told[text] {
				told[text] = true
				say("!", "%s", text)
			}
		}
	}()
	return func() {
		close(i.jobs)
		select {
		case <-done:
		case <-time.After(time.Second):
			cancel()
			<-done
		}
		cancel()
	}
}

func (i *informer) run(what string, env []string, args ...string) {
	cmd := exec.CommandContext(i.ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = i.folder, append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = messages, messages
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C is for the program
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	select {
	case i.jobs <- job{cmd, what}:
	default:
		say("!", "%s is too slow, so it doesn't get this result", what)
	}
}

func (r *runner) inform(e control.Event) {
	i, result := &r.informer, result(e)
	if i.jobs == nil || result == "" {
		return
	}
	if i.command != "" {
		pid := ""
		if r.alive {
			pid = fmt.Sprint(r.s.Conn.PID)
		}
		i.run("the -on-patch command", []string{
			"HOTCRAFT_RESULT=" + result,
			"HOTCRAFT_TEXT=" + short32K(e.Message),
			"HOTCRAFT_FILES=" + short32K(strings.Join(e.Files, "\n")),
			"HOTCRAFT_FUNCTIONS=" + short32K(strings.Join(e.Functions, "\n")),
			"HOTCRAFT_PID=" + pid,
		}, "sh", "-c", i.command)
	}
	if i.notify {
		title, text := results[result]+": "+filepath.Base(cmp.Or(r.exe, r.args[0])), e.Message
		if result == "error" && len(e.Errors) > 0 {
			d := e.Errors[0]
			text = fmt.Sprintf("%s:%d: %s", filepath.Base(d.File), d.Line, d.Message)
		}
		if t := []rune(text); len(t) > 200 {
			text = string(t[:200]) + "…"
		}
		i.run("the notification", nil, notifier()(title, text)...)
	}
}

func short32K(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) > 32<<10 {
		s = strings.ToValidUTF8(s[:32<<10], "")
	}
	return s
}

func notifier() func(title, text string) []string {
	if _, err := exec.LookPath("osascript"); err == nil {
		return func(title, text string) []string {
			return []string{"osascript", "-e", "on run argv", "-e", "display notification (item 2 of argv) with title (item 1 of argv)", "-e", "end run", title, text}
		}
	}
	if _, err := exec.LookPath("notify-send"); err == nil {
		return func(title, text string) []string {
			return []string{"notify-send", "--app-name=hotcraft", "--", title, html.EscapeString(text)}
		}
	}
	return nil
}
