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

// Respond puts the options of response files, @file, in their place: the ones that
// hotcraft changes may be among them. All are then spelled as Plainly does.
func (e *Entry) Respond() {
	r := response{e.Compiler(), e.Dir}
	out := e.Args[:1:1]
	for _, a := range e.Args[1:] {
		out = append(out, r.read(a, 0)...)
	}
	e.Args = Plainly(out)
}

// Response splits the text of a response file as the compiler does, or as most do if
// that is empty. dir is the folder of the command, also for a file that another one names.
func Response(text, dir string, compiler []string) []string {
	return response{compiler, dir}.split(text, 0)
}

type response struct {
	compiler []string
	dir      string
}

func (r response) read(arg string, depth int) []string {
	name, ok := strings.CutPrefix(arg, "@")
	if !ok || depth > 8 {
		return []string{arg}
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(r.dir, name)
	}
	text, err := os.ReadFile(name)
	if err != nil {
		return []string{arg}
	}
	return r.split(string(text), depth+1)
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
