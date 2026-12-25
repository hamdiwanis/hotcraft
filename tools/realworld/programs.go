package main

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

var programs = []*program{doom, redis, openttd, imgui, tmux, sqlite}

// ask runs a client of the program and returns what it prints.
func (r *run) ask(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, b)
	}
	return strings.TrimSpace(string(b)), nil
}

// talk writes a line to the program and returns its answer up to the mark.
func (r *run) talk(line, mark string) (string, error) {
	at := r.out.size()
	if _, err := fmt.Fprint(r.in, line); err != nil {
		return "", err
	}
	var got string
	var ok bool
	if !poll(10*time.Second, func() bool {
		got, _, ok = strings.Cut(r.out.from(at), mark)
		return ok || r.over()
	}) || !ok {
		return "", fmt.Errorf("no answer to %q: %s", line, got)
	}
	return strings.TrimSpace(got), nil
}
