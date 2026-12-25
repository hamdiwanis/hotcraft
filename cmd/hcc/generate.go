package main

import (
	"bytes"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// It returns the files and what changed as they are after the command, or false
// if there is nothing to patch with.
func (r *runner) generate(now map[string]string, changed map[string]bool) (map[string]string, map[string]bool, bool) {
	set := &r.settings
	if set.Generate == "" {
		return now, changed, true
	}
	wanted := len(set.GenerateFrom) == 0 || r.unmade != nil
	for _, f := range r.s.Inputs {
		wanted = wanted || changed[f]
	}
	if !wanted {
		return now, changed, true
	}
	t := time.Now()
	maps.Copy(changed, r.unmade)
	folder := filepath.Dir(set.Path)
	read := append(slices.Collect(maps.Keys(changed)), r.s.Inputs...)
	var out string
	var err error
	var used map[string]string
	for range 3 { // a save during the command may have come too late for it
		before := stamps(read)
		if out, err = r.shell(set.Generate, folder); errors.Is(err, errStopped) {
			return now, changed, false
		}
		if used = fresh(read); len(diff(before, used)) == 0 {
			break
		}
	}
	now = fresh(r.s.Files())
	now, made := r.settle(now, diff(r.seen, now))
	maps.Copy(changed, made)
	for _, f := range r.s.Inputs {
		now[f] = used[f] // so that a later save of it is seen
	}
	if err != nil {
		r.seen, r.noticed, r.unmade = now, time.Time{}, changed
		e := control.Event{Event: "error", Diagnostics: control.Diagnose(out, folder)}
		if len(e.Errors) > 0 {
			e.Event = "compile_error"
		}
		e.Add(r.diagnostics(nil))
		r.failed(e, "the generate command failed (%v); %s\n%s", err, r.still(), out)
		return now, changed, false
	}
	if r.verbose {
		say("·", "generated in %v", time.Since(t).Round(time.Millisecond))
	}
	for _, f := range r.s.Inputs {
		if !r.s.Compiles(f) {
			delete(changed, f)
		}
	}
	r.s.Inputs, r.unmade = set.Inputs(), nil
	return now, changed, true
}

// errStopped means that the program or hcc has to end first.
var errStopped = errors.New("stopped")

func (r *runner) shell(command, folder string) (string, error) {
	cmd := exec.Command("sh", "-c", command)
	var out bytes.Buffer
	cmd.Dir, cmd.Stdout, cmd.Stderr = folder, &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C is for the program
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if cmd.ProcessState.Success() {
			err = nil
		}
		return tail(out.String(), 100), err
	case err := <-r.done():
		r.s.Done <- err
	case sig := <-r.term:
		r.term <- sig
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	<-done
	return "", errStopped
}
