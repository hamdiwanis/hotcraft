package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/record"
	"github.com/hamdiwanis/hotcraft/internal/session"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

func (r *runner) folder() string {
	if r.db == "" || record.Is(r.db) {
		return filepath.Dir(r.exe)
	}
	return r.db
}

// distrust says what to do about a file that somebody else can change. dir has
// the compile commands.
func distrust(err error, dir string, pid int) error {
	var f *trust.Foreign
	if !errors.As(err, &f) {
		return err
	}
	const refused = "hcc doesn't run the commands in it"
	if f.UID < 0 {
		return fmt.Errorf("%w, so %s. Change that with chmod o-w, or, if you trust all of them, name the folder with -p %s", err, refused, compdb.Quote(here(dir)))
	}
	text := ""
	if pid != 0 && os.Geteuid() == 0 {
		text = fmt.Sprintf(". If the program is theirs too, you can also run hcc as %s", f.Owner())
	}
	return fmt.Errorf("%w, so %s. If you trust %s, name the folder with -p %s%s", err, refused, f.Owner(), compdb.Quote(here(dir)), text)
}

func (r *runner) read(ctx context.Context) (int, error) {
	compiled, err := r.s.Read(ctx, r.db, r.exe)
	return compiled, distrust(err, r.folder(), r.pid)
}

func (r *runner) hasDatabase() bool {
	_, err := os.Stat(compdb.Path(r.folder()))
	return !errors.Is(err, fs.ErrNotExist)
}

func (r *runner) record() error {
	if r.rec != nil || r.hasDatabase() {
		return nil
	}
	var rec *record.Recorder
	err := r.during(nil, func(ctx context.Context) (err error) {
		rec, err = record.Open(ctx, cmp.Or(r.base, "."))
		return err
	})
	if err == nil {
		r.rec = rec
	}
	return err
}

func (r *runner) findCommands() {
	if r.pid == 0 {
		trust.Named(r.exe)
	}
	switch {
	case r.rec != nil && !r.hasDatabase():
		if r.db != "" && !record.Is(r.db) {
			r.say("·", "there is no %s, so hcc learns the commands from the build", here(compdb.Path(r.db)))
		}
		r.db = r.rec.Path
	case record.Is(r.db):
	case r.db != "":
		r.rec = nil
	default:
		found := ""
		if r.pid != 0 && !r.hasDatabase() {
			found = record.Find(r.exe)
		}
		r.db, r.rec = cmp.Or(found, r.folder()), nil
	}
}

func (r *runner) advise(err error) error {
	switch {
	case errors.As(err, new(*trust.Foreign)):
		return distrust(err, r.folder(), r.pid)
	case r.pid == 0 && runs(r.exe) != "":
		return r.astray(fmt.Errorf("%s is a script. Name the program that it starts with -exe", r.exe), "-exe")
	case errors.Is(err, session.ErrUnknown):
		if r.pid != 0 {
			return fmt.Errorf("hcc doesn't know how %s is compiled now: it was built again since hcc watched its build.\n%s", filepath.Base(r.exe), r.needsDatabase())
		}
		return fmt.Errorf("hcc doesn't know how %s is compiled, because the build had no reason to do it now.\nTo show it once, %s", filepath.Base(r.exe), r.howToRecord())
	case errors.Is(err, fs.ErrNotExist) && r.command == "" && !r.hasDatabase():
		or := ", or the command that builds the program with -build"
		if r.pid != 0 {
			or = ""
		}
		return r.astray(fmt.Errorf("%w\nhcc needs to know how the program is compiled. Give it the folder with compile_commands.json with -p%s", err, or), "-p", "-build")
	}
	return err
}

// astray says so if one of these options of hcc went to the program instead.
func (r *runner) astray(err error, options ...string) error {
	for _, a := range r.given {
		if a == "--" {
			break
		}
		name, _, _ := strings.Cut(strings.Replace(a, "--", "-", 1), "=")
		if slices.Contains(options, name) {
			return fmt.Errorf("%w.\n%s comes after %s here, so that got it. Put it before", err, name, r.args[0])
		}
	}
	return err
}

// locate finds the command to start.
func (r *runner) locate() (string, error) {
	name := r.args[0]
	path, err := exec.LookPath(name)
	if err == nil {
		return path, nil
	}
	fi, missing := os.Stat(name)
	switch {
	case missing == nil && decl.Dialect(name) != "":
		return "", fmt.Errorf("%s is a source file. Give hcc the program that is built from it", name)
	case missing == nil && fi.Mode().IsRegular() && !strings.Contains(name, "/"):
		return "", fmt.Errorf("there is no command %s; did you mean ./%[1]s?", name)
	case missing == nil:
		return "", err
	case name == r.settings.Program && strings.Contains(name, " "):
		return "", fmt.Errorf(`there is no program %s. In hotcraft.json, its arguments go into "args"`, name)
	case r.command != "":
		return "", fmt.Errorf("there is no program %s; does the build make it under another name?", name)
	}
	return "", r.astray(fmt.Errorf("there is no program %s. Build it first, or give hcc the command for that with -build", name), "-build")
}

func (r *runner) warnMissing() {
	text := ""
	if missing, of := r.s.Unread(); len(missing) > 0 {
		var names []string
		for _, f := range missing {
			names = append(names, here(f))
		}
		text = fmt.Sprintf("hcc doesn't know yet how to compile %d of %d files, because the build had no reason to do it now: %s\nA save there, or in a header, restarts the program. To have those patched too, %s", len(missing), of, list(names, r.verbose), r.howToRecord())
		if r.pid != 0 {
			text = fmt.Sprintf("hcc doesn't know how to compile %d of %d files: %s\nA save there, or in a header, is refused. For those too, %s", len(missing), of, list(names, r.verbose), r.needsDatabase())
		}
	}
	if text != "" && text != r.missed {
		r.say("!", "%s", text)
	}
	r.missed = text
}

func here(path string) string {
	if dir, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	return path
}

// What the build made from them may be from before a save.
func (r *runner) discardMissing() {
	if missing, _ := r.s.Unread(); r.rec != nil {
		r.rec.Discard(missing)
	}
}

func (r *runner) howToRecord() string {
	how := "delete the object files once (often with `make clean`)"
	if c := cleaning(r.command); c != "" {
		how = "run `" + c + "` once"
	}
	return how + " and start hcc again.\nIf that doesn't help, " + r.needsDatabase()
}

func (r *runner) needsDatabase() string {
	return "hcc needs a compile_commands.json and its folder with -p" + r.database()
}

func cleaning(command string) string {
	f := strings.Fields(command)
	if len(f) == 0 || strings.ContainsAny(command, "&|;$`'\"") {
		return ""
	}
	where := func(options ...string) string {
		s := f[0]
		for i := 1; i+1 < len(f); i++ {
			if slices.Contains(options, f[i]) {
				s += " " + f[i] + " " + f[i+1]
			}
		}
		return s
	}
	switch filepath.Base(f[0]) {
	case "make", "gmake":
		return where("-C", "-f") + " clean"
	case "ninja":
		return where("-C", "-f") + " -t clean"
	case "cmake":
		if s := where("--build"); s != f[0] {
			return s + " --target clean"
		}
	}
	return ""
}

func (r *runner) database() string {
	dir, err := filepath.Abs(r.folder())
	for ; err == nil; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "CMakeCache.txt")); err == nil {
			return ". `cmake -DCMAKE_EXPORT_COMPILE_COMMANDS=ON " + dir + "` makes one"
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return ""
}
