package session

import (
	"runtime"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type Settings struct {
	Ignored   func(path string) bool // a save of it is nothing to react to
	Add, Drop []string               // compiler options that don't change the code
	Jobs      int                    // how many compiles run at once

	Children     bool          // also edit the instances that the program starts itself
	Keep         int64         // for the next run: how many bytes of object files
	KeepIn       string        // or "" for hcc's own folder
	CompileLimit time.Duration // how long a compile may take; 0 for as long as it wants

	Compiling func(command string) // told about each compile; may be called at any time
}

func (s *Session) Commands() []compdb.Entry {
	var out []compdb.Entry
	for _, u := range s.units {
		out = append(out, u.Entry)
	}
	return out
}

// It has a reason for each file whose saves will be refused.
func (s *Session) Unsure() map[string]string {
	out := map[string]string{}
	for f, u := range s.exe.prog.Unsure {
		out[f] = u.Why
	}
	for f, why := range s.exe.prog.Foreign {
		if why != "" {
			out[f] = why
		}
	}
	return out
}

func (s *Session) ignored(path string) bool {
	return s.settings.Ignored != nil && s.settings.Ignored(path)
}

func (s *Settings) jobs() int {
	if s.Jobs > 0 {
		return s.Jobs
	}
	return max(1, runtime.NumCPU()-2)
}

func (s *Settings) change(entries []compdb.Entry) {
	for i := range entries {
		e := &entries[i]
		e.Args = slices.DeleteFunc(slices.Clone(e.Args), func(a string) bool { return slices.Contains(s.Drop, a) })
		e.Args = append(e.Args, s.Add...)
	}
}
