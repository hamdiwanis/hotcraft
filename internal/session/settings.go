package session

import (
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type Settings struct {
	Ignored   func(path string) bool // a save of it is nothing to react to
	Add, Drop []string               // compiler options that don't change the code
	Jobs      int                    // how many compiles run at once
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
