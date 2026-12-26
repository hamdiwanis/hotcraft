package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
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
		if out, err = r.team.generate(stamps(r.s.Inputs), func() (string, error) { return r.shell(set.Generate, folder) }); errors.Is(err, errStopped) {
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
		r.s.Tell(changed)
		e := control.Event{Event: "error", Diagnostics: control.Diagnose(out, folder)}
		if len(e.Errors) > 0 {
			e.Event = "compile_error"
		}
		e.Add(r.diagnostics(nil))
		r.failed(e, "the generate command failed (%v); %s\n%s", err, r.still(), out)
		return now, changed, false
	}
	if r.verbose {
		r.say("·", "generated in %v", time.Since(t).Round(time.Millisecond))
	}
	for _, f := range r.s.Inputs {
		if !r.s.Compiles(f) {
			delete(changed, f)
		}
	}
	r.undone(r.unmade)
	r.s.Inputs, r.unmade = set.Inputs(), nil
	return now, changed, true
}

func (r *runner) shell(command, folder string) (out string, err error) {
	cmd := child.Alone(exec.Command("sh", "-c", command)) // Ctrl-C is for the program
	cmd.Dir = folder
	err = r.during(nil, func(ctx context.Context) (err error) {
		out, err = child.Output(ctx, cmd)
		return err
	})
	return tail(out, 100), err
}

// rewritten says that a build after a build changed the same files.
func rewritten(say func(mark, format string, args ...any), late []string) {
	change := "changes"
	if len(late) > 1 {
		change = "change"
	}
	say("!", "%s %s during every build, so the program may lack what you just saved there", files(late, 0, false), change)
}

func textsOf(files []string) (sums [][sha256.Size]byte) {
	for _, f := range files {
		sum, _ := sumOf(f)
		sums = append(sums, sum)
	}
	return sums
}

// within reports whether all of the files are among others.
func within(late, others []string) bool {
	return !slices.ContainsFunc(late, func(f string) bool { return !slices.Contains(others, f) })
}
