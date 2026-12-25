package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/config"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// A program or a command runs in the folder where it was written down.
func (r *runner) configure(fs *flag.FlagSet, log *string) error {
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	set, err := config.Find(here)
	if errors.Is(err, config.ErrForeign) {
		say("!", "%v, so hcc doesn't use it", err)
		return nil
	}
	if set == nil || err != nil {
		return err
	}
	r.settings = *set
	if r.pid != 0 {
		set.Build = "" // hcc attach never builds
	}
	folder := filepath.Dir(set.Path)
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	path := func(name string, value *string, other string) {
		if !given[name] {
			*value = set.In(other)
		} else if *value != "" && !filepath.IsAbs(*value) {
			*value = filepath.Join(here, *value)
		}
	}
	path("p", &r.db, set.CompileCommands)
	path("log", log, set.Log)

	var taken []string
	r.base = here
	if !given["build"] && set.Build != "" {
		r.command, r.base = set.Build, folder
		taken = append(taken, "build: "+set.Build)
	}
	if set.Generate != "" {
		taken = append(taken, "generate: "+set.Generate)
	}
	if len(r.args) == 0 && set.Program != "" {
		r.args = append([]string{set.Program}, set.Args...)
		taken = append([]string{"program: " + compdb.Quote(r.args...)}, taken...)
		if err := errors.Join(os.Chdir(folder), os.Setenv("PWD", folder)); err != nil {
			return err
		}
	}
	if len(taken) > 0 {
		say("›", "from %s\n%s", set.Path, strings.Join(taken, "\n"))
	}
	return nil
}

func (r *runner) choices() session.Settings {
	set := &r.settings
	out := session.Settings{Ignored: set.Ignored, Add: set.AddOptions, Drop: set.DropOptions, Jobs: set.Jobs}
	if r.verbose {
		out.Compiling = func(dir string, args []string) {
			say("$", "cd %s && %s", compdb.Quote(dir), compdb.Quote(args...))
		}
	}
	return out
}
