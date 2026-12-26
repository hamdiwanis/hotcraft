package partial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

// A project leaves all compiles to its own build tool, so files come out as in a full build.
type project interface {
	refresh() error                                // the build files
	steps(object string) (map[string]*step, error) // to make what it is part of
	build(paths []string) error
}

func open(ctx context.Context, dir string, say func(string)) (project, error) {
	for d := dir; ; d = filepath.Dir(d) {
		if file := filepath.Join(d, "build.ninja"); exists(file) {
			t, err := tool(file, d, "ninja")
			return &ninja{ctx: ctx, dir: d, tool: t, say: say}, err
		}
		if file := filepath.Join(d, "CMakeFiles", "Makefile2"); exists(file) {
			t, err := tool(file, d, "make")
			return &makefiles{ctx: ctx, dir: d, tool: t, say: say}, err
		}
		if d == filepath.Dir(d) {
			return nil, fmt.Errorf("%s isn't built by Ninja or by Makefiles from CMake; start the test with hcc run -build CMD", dir)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var makeProgram = regexp.MustCompile(`(?m)^CMAKE_MAKE_PROGRAM:\w+=(.+)$`)

// tool returns the program that builds what the file says.
func tool(file, dir, name string) (string, error) {
	if err := trust.Check(file); err != nil {
		return "", err
	}
	b, err := trust.Read(filepath.Join(dir, "CMakeCache.txt"))
	if m := makeProgram.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return name, err
}

type ninja struct {
	ctx       context.Context
	dir, tool string
	say       func(string)
}

func (n *ninja) run(args ...string) (string, error) {
	cmd := exec.Command(n.tool, append([]string{"-C", n.dir}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := child.Run(n.ctx, cmd); n.ctx.Err() != nil {
		return "", context.Cause(n.ctx)
	} else if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args, " "), err, bytes.TrimSpace(append(out.Bytes(), stderr.Bytes()...)))
	}
	return out.String(), nil
}

func (n *ninja) rel(paths []string) []string {
	var out []string
	for _, p := range paths {
		if r, err := filepath.Rel(n.dir, p); err == nil && filepath.IsLocal(r) {
			p = r
		}
		out = append(out, p)
	}
	return out
}

func (n *ninja) refresh() error { return n.build([]string{filepath.Join(n.dir, "build.ninja")}) }

func (n *ninja) steps(object string) (map[string]*step, error) {
	text, err := n.run(append([]string{"-t", "query"}, n.rel([]string{object})...)...)
	if err != nil {
		return nil, err
	}
	var users []string
	_, text, _ = strings.Cut(text, "\n  outputs:\n")
	for l := range strings.Lines(text) {
		p, ok := strings.CutPrefix(l, "    ")
		if !ok {
			break
		}
		users = append(users, strings.TrimSpace(p))
	}
	if len(users) == 0 {
		return nil, nil
	}
	text, err = n.run(append([]string{"-t", "commands"}, users...)...)
	if err != nil || !strings.Contains(text, ".rsp") {
		return steps(n.dir, strings.Split(text, "\n")), err
	}
	// Ninja only writes a file with arguments while the command runs.
	text, err = n.run("-t", "compdb", "-x")
	if err != nil {
		return nil, err
	}
	var edges []struct{ Command string }
	if err := json.Unmarshal([]byte(text), &edges); err != nil {
		return nil, err
	}
	var lines []string
	for _, e := range edges {
		lines = append(lines, e.Command)
	}
	return steps(n.dir, lines), nil
}

func (n *ninja) build(paths []string) error {
	paths = n.rel(paths)
	for i, p := range paths {
		// The links that a versioned library is loaded by are made after it.
		if name, _, ok := strings.Cut(p, ".so."); ok {
			if _, err := n.run("-t", "query", name+".so"); err == nil {
				paths[i] = name + ".so"
			}
		}
	}
	for told := false; busy(n.dir) && n.ctx.Err() == nil; pause(n.ctx) {
		// Its own check: a file that is being written doesn't count.
		if out, err := n.run(append([]string{"-n"}, paths...)...); err == nil && strings.Contains(out, "no work to do") {
			return nil
		}
		if !told {
			told = true
			n.say("a build is running in " + n.dir + "; waiting for the files that the test needs")
		}
	}
	return show(n.ctx, exec.Command(n.tool, append([]string{"-C", n.dir}, paths...)...))
}

// pause waits before busy is asked again.
func pause(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(200 * time.Millisecond):
	}
}

func show(ctx context.Context, cmd *exec.Cmd) error {
	out := &quiet{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := child.Run(ctx, cmd); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

type quiet struct{ rest []byte }

func (q *quiet) Write(b []byte) (int, error) {
	q.rest = append(q.rest, b...)
	for {
		i := bytes.IndexByte(q.rest, '\n')
		if i < 0 {
			return len(b), nil
		}
		l := q.rest[:i+1]
		if !bytes.HasPrefix(l, []byte("ninja: ")) || !bytes.Contains(l, []byte("no work to do")) && !bytes.Contains(l, []byte("Entering directory")) {
			os.Stderr.Write(l)
		}
		q.rest = q.rest[i+1:]
	}
}

// busy reports whether a build is running in dir. Two at once would write the same files.
func busy(dir string) bool {
	names := []string{"ninja", "ninja-build", "make", "gmake"}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if runtime.GOOS == "darwin" {
		args := []string{"-a", "-d", "cwd", "-Fn"}
		for _, n := range names {
			args = append(args, "-c", n)
		}
		out, _ := exec.Command("lsof", args...).Output()
		return slices.Contains(strings.Split(string(out), "\n"), "n"+dir)
	}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		b, _ := os.ReadFile(filepath.Join("/proc", p.Name(), "comm"))
		if cwd, err := os.Readlink(filepath.Join("/proc", p.Name(), "cwd")); err == nil && cwd == dir && slices.Contains(names, strings.TrimSpace(string(b))) {
			return true
		}
	}
	return false
}
