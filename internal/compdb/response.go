package compdb

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

// Split breaks a command line into words the way a POSIX shell does, without
// any expansion.
func Split(s string) ([]string, error) {
	out, open := cut(s, true)
	if open {
		return nil, fmt.Errorf("unclosed quote in %q", s)
	}
	return out, nil
}

// cut splits as a shell, or as clang and gcc up to 14 split a response file: there
// a backslash also counts between quotes. open is true if a quote has no end.
func cut(s string, shell bool) (out []string, open bool) {
	var w strings.Builder
	in, quote := false, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && (!shell || quote == 0 || quote == '"' && strings.IndexByte("\"\\$`\n", s[i+1]) >= 0):
			i++
			if !shell || s[i] != '\n' {
				w.WriteByte(s[i])
				in = true
			}
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			w.WriteByte(c)
		case c == '\'' || c == '"':
			quote, in = c, true
		case strings.IndexByte(" \t\r\n\v\f", c) >= 0:
			if in {
				out = append(out, w.String())
				w.Reset()
				in = false
			}
		default:
			w.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, w.String())
	}
	return out, quote != 0
}

// Respond puts the options of response files, @file, and of clang's --config in their
// place: the ones that hotcraft changes may be among them. All are then spelled as
// Plainly does. It returns the files.
func (e *Entry) Respond(files Files) (from []string) {
	r := response{compiler: e.Compiler(), dir: e.Dir, files: files, from: &from}
	var args, rest []string
	for _, a := range e.Args[len(r.compiler):] {
		args = append(args, r.read(a, 0)...)
	}
	out := slices.Clip(r.compiler)
	for i := 0; i < len(args); i++ {
		name, ok := strings.CutPrefix(args[i], "--config=")
		used := i
		if args[i] == "--config" && i+1 < len(args) {
			name, ok, used = args[i+1], true, i+1
		}
		if ok && strings.Contains(name, "/") { // others are in folders that only clang knows
			if text, ok := r.open(name); ok {
				out, i = append(append(out, r.config(name, text)...), "-Wno-unused-command-line-argument"), used
				continue
			}
		}
		rest = append(rest, args[i])
	}
	e.Args = Plainly(append(out, rest...))
	defer func() { e.From = from }()
	for _, path := range e.specs() {
		if text, ok := r.open(path); ok {
			e.keep(path, sum(text))
		}
	}
	return from
}

// specs lists the files of -specs, which only the compiler reads.
func (e *Entry) specs() (out []string) {
	for _, a := range e.Args {
		if name, ok := strings.CutPrefix(strings.Replace(a, "--specs=", "-specs=", 1), "-specs="); ok {
			out = append(out, response{dir: e.Dir}.path(name))
		}
	}
	return out
}

// Response splits the text of a response file, @file, as the compiler does, or as most do
// if that is empty. dir is the folder of the command, also for a file that another one names.
// All of them go to files.
func Response(arg, text, dir string, compiler []string, files Files) []string {
	r := response{compiler: compiler, dir: dir, files: files}
	files[r.path(arg[1:])] = file{text: text, read: true}
	return r.split(text, 0)
}

type response struct {
	compiler []string
	dir      string
	files    Files
	from     *[]string // gets the files, unless it is nil
}

func (r response) path(name string) string {
	if !filepath.IsAbs(name) {
		name = filepath.Join(r.dir, name)
	}
	return name
}

func (r response) open(name string) (string, bool) {
	name = r.path(name)
	text, ok := r.files.read(name)
	if ok && r.from != nil {
		*r.from = append(*r.from, name)
	}
	return text, ok
}

func (r response) read(arg string, depth int) []string {
	name, ok := strings.CutPrefix(arg, "@")
	if !ok || name == "" || depth > 8 {
		return []string{arg}
	}
	text, ok := r.open(name)
	if !ok {
		return []string{arg}
	}
	return r.split(text, depth+1)
}

// config returns the options of a file for --config. Those with a $ are for the linker.
func (r response) config(name, text string) []string {
	r.dir = filepath.Dir(r.path(name))
	lines := strings.Split(strings.ReplaceAll(text, "\\\n", ""), "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") })
	list, _ := cut(strings.ReplaceAll(strings.Join(lines, "\n"), "<CFGDIR>", r.dir), false)
	var out []string
	for _, a := range list {
		if !strings.HasPrefix(a, "$") {
			out = append(out, r.read(a, 1)...)
		}
	}
	return out
}

func (r response) split(text string, depth int) (out []string) {
	list, _ := cut(text, false)
	if other, _ := cut(text, true); !slices.Equal(list, other) && r.asShell() {
		list = other
	}
	for _, a := range list {
		out = append(out, r.read(a, depth)...)
	}
	return out
}

var asShell sync.Map // by command and folder

// asShell asks the compiler how it splits: gcc does it as a shell since version 15.
func (r response) asShell() bool {
	if len(r.compiler) == 0 {
		return false
	}
	key := Quote(append([]string{r.dir}, r.compiler...)...)
	if v, ok := asShell.Load(key); ok {
		return v.(bool)
	}
	dir, err := private.Temporary()
	if err != nil {
		return false
	}
	defer private.Remove(dir)
	file := filepath.Join(dir, "a.rsp")
	if os.WriteFile(file, []byte(`'-DHOTCRAFT=\\'`), 0o600) != nil {
		return false
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	cmd := child.Alone(exec.CommandContext(ctx, r.compiler[0], append(slices.Clone(r.compiler[1:]), "@"+file, "-dM", "-E", "-x", "c", os.DevNull)...))
	cmd.Dir = r.dir
	said, _ := cmd.Output()
	is := strings.Contains(string(said), `#define HOTCRAFT \\`)
	asShell.Store(key, is)
	return is
}
