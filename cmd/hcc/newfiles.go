package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// newFiles says what a save did with files that the program didn't have, and
// with functions that it doesn't have.
func (h *runner) newFiles(r *session.Result) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	for _, f := range r.New {
		if f.Like == "" {
			add("%s is new in the program", filepath.Base(f.Source))
			continue
		}
		who := "compile_commands.json doesn't have it, so make sure that the next build does"
		if h.rec != nil {
			who = "Make sure that the next build has it too"
		}
		add("%s is new in the program, compiled like %s. %s", filepath.Base(f.Source), filepath.Base(f.Like), who)
	}
	for _, m := range r.Taken {
		add("%s has functions or variables that were in %s. The variables keep their values", filepath.Base(m.To), filepath.Base(m.From))
	}
	if len(r.Idle) > 0 {
		add("nothing in the program uses %s yet", list(r.Idle, h.verbose))
	}
	if len(r.Patched) == 0 {
		if n := unused(r.Unused); n != "" {
			add("nothing in the program uses %s yet", n)
		}
	}
	for _, d := range r.Doubles {
		add("%s has its own %s now, which began with its initial value. The one in %s keeps its value", filepath.Base(d.Source), d.Name, filepath.Base(d.Other))
	}
	for _, o := range r.Rivals {
		add("the program has its own %s. To use the one in %s, build and start it again", o.Name, filepath.Base(o.Source))
	}
	if n := unused(r.Listed); n != "" {
		add("compile_commands.json has %s now. Nothing in the program uses it yet", n)
	}
	if n := unused(r.Dropped); n != "" {
		add("compile_commands.json doesn't have %s anymore. The program keeps what it has of it until a restart", n)
	}
	for _, o := range r.Options {
		add("%s. That takes effect when the program is built and started again", o)
	}
	return out
}

func unused(paths []string) string {
	var names []string
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	return strings.TrimSpace(list(names, false))
}
