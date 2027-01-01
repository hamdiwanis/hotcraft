package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/config"
	"github.com/hamdiwanis/hotcraft/internal/session"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

// compileLimit is long enough for the slowest file that compiles at all.
const compileLimit = 10 * time.Minute

const cacheSize = 2000 << 20

// A program or a command runs in the folder where it was written down.
func (r *runner) configure(fs *flag.FlagSet, log *string) error {
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	if r.pid == 0 { // what is there runs anyway
		trust.Named(here)
	}
	if r.db != "" {
		trust.Named(compdb.Path(r.db))
	}
	set, err := config.Find(here)
	var f *trust.Foreign
	if errors.As(err, &f) {
		say("!", "%v, so hcc doesn't use it. %s", err, r.toUse(f))
		return nil
	}
	if set == nil || err != nil {
		return err
	}
	r.settings = *set
	if r.pid != 0 {
		set.Build, set.Exe = "", "" // hcc attach never builds
	} else if len(r.args) > 0 && set.Program != "" {
		set.Exe = "" // it belongs to that program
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
	if r.db != "" {
		trust.Named(compdb.Path(r.db))
	}
	path("log", log, set.Log)
	path("exe", &r.exe, set.Exe)

	var taken []string
	command := func(name string, value, in *string, other string) {
		*in = here
		if !given[name] && other != "" {
			*value, *in = other, folder
			taken = append(taken, strings.ReplaceAll(name, "-", "_")+": "+other)
		}
	}
	command("build", &r.command, &r.base, set.Build)
	command("on-patch", &r.informer.command, &r.informer.folder, set.OnPatch)
	if set.Generate != "" {
		taken = append(taken, "generate: "+set.Generate)
	}
	if !given["notify"] {
		r.informer.notify = set.Notify
	}
	if !given["manual"] {
		r.hold.on = set.Manual
	}
	if len(r.args) == 0 && set.Program != "" {
		r.args = append([]string{set.Program}, set.Args...)
		if r.and == nil {
			for _, s := range slices.Backward(set.And) {
				args, err := compdb.Split(s)
				if err != nil {
					return fmt.Errorf(`%s: "and": %w`, set.Path, err)
				}
				r.and = append([][]string{args}, r.and...)
				taken = append([]string{"and: " + s}, taken...)
			}
		}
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

// toUse says how to use the settings of somebody else all the same.
func (r *runner) toUse(f *trust.Foreign) string {
	switch {
	case f.UID < 0:
		return "Change that with chmod o-w"
	case r.pid != 0:
		return "If you trust " + f.Owner() + ", name the folder of their compile_commands.json with -p"
	}
	return "If you trust " + f.Owner() + ", start hcc in the folder of the file"
}

func (r *runner) choices() session.Settings {
	set := &r.settings
	out := session.Settings{Ignored: set.Ignored, Add: set.AddOptions, Drop: set.DropOptions, Jobs: set.Jobs, Children: set.Children, CompileLimit: compileLimit, Keep: cacheSize}
	if set.CompileLimit != nil {
		out.CompileLimit = time.Duration(*set.CompileLimit) * time.Second
	}
	if set.CacheSize != nil {
		out.Keep = int64(*set.CacheSize) << 20
	}
	if in := os.Getenv("HOTCRAFT_CACHE"); in == "off" {
		out.Keep = 0
	} else if filepath.IsAbs(in) {
		out.KeepIn = in
	}
	if r.verbose {
		out.Compiling = func(command string) { say("$", "%s", command) }
	}
	return out
}
