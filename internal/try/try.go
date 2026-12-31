package try

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type Ready struct {
	DB    string // the folder with compile_commands.json
	Build string // the command that builds it
	Args  []string
}

const mark = "hcc-try"

// Get uses what an earlier run left in dir again, with the changes made to it.
// It stops when ctx ends, with all that it has started.
func (p *Program) Get(ctx context.Context, dir string, note func(format string, args ...any)) (*Ready, error) {
	if err := p.check(ctx); err != nil {
		return nil, err
	}
	if err := p.claim(dir); err != nil {
		return nil, err
	}
	if err := p.checkout(ctx, dir, note); err != nil {
		return nil, err
	}
	data := filepath.Join(dir, p.data.dir)
	if err := p.data.get(ctx, data, note); err != nil {
		return nil, err
	}
	build, err := p.configure(ctx, dir)
	if err != nil {
		return nil, err
	}
	r := &Ready{
		DB:    build,
		Build: fmt.Sprintf("cmake --build %s --target %s --parallel %d", compdb.Quote(build), p.target, runtime.NumCPU()),
		Args:  []string{filepath.Join(build, p.path)},
	}
	for _, a := range p.args {
		r.Args = append(r.Args, strings.Replace(a, "DATA", data, 1))
	}
	return r, nil
}

func (p *Program) check(ctx context.Context) error {
	compiler := "gcc or clang"
	if runtime.GOOS == "darwin" {
		compiler += " (xcode-select --install)"
	}
	if err := compile(ctx, ""); err != nil {
		return fmt.Errorf("%s needs a C compiler; install %s first", p.Name, compiler)
	}
	var missing []need
	for _, n := range slices.Concat(tools, p.needs) {
		_, err := exec.LookPath(n.name)
		if n.header != "" {
			err = compile(ctx, "#include <"+n.header+">\n")
		}
		if err != nil {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	var names []string
	for _, n := range missing {
		names = append(names, n.name)
	}
	text := fmt.Sprintf("%s needs %s; install that first", p.Name, strings.Join(names, ", "))
	for i, m := range managers {
		if _, err := exec.LookPath(m.name); err != nil {
			continue
		}
		text += ":\n" + m.install
		for _, n := range missing {
			text += " " + n.packages[i]
		}
		break
	}
	return errors.New(text)
}

func compile(ctx context.Context, text string) error {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	cmd := exec.Command(cc, "-fsyntax-only", "-I/opt/homebrew/include", "-I/opt/local/include", "-I"+os.Getenv("HOMEBREW_PREFIX")+"/include", "-x", "c", "-")
	cmd.Stdin = strings.NewReader(text)
	return child.Run(ctx, cmd)
}

func (p *Program) claim(dir string) error {
	is, err := os.ReadFile(filepath.Join(dir, ".git", mark))
	if err == nil && string(is) == p.Name {
		return nil
	}
	there, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(there) > 0 {
		return fmt.Errorf("%s has other files in it, and hcc won't touch them; name another folder with -dir", dir)
	}
	info := filepath.Join(dir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return err
	}
	return errors.Join(
		os.WriteFile(filepath.Join(info, "exclude"), []byte("/build/\n/"+p.data.dir+"/\n"), 0o644),
		os.WriteFile(filepath.Join(dir, ".git", mark), []byte(p.Name), 0o644))
}

func (p *Program) checkout(ctx context.Context, dir string, note func(string, ...any)) error {
	if _, err := git(ctx, dir, "rev-parse", "-q", "--verify", "HEAD"); err == nil {
		return nil
	}
	where, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	note("fetching %s into %s", p.source, where)
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "protocol.http.allow=never", "-c", "protocol.git.allow=never", "fetch", "-q", "--no-tags", "--depth", "1", p.source, p.commit},
		{"checkout", "-q", "-f", "--detach", p.commit},
	} {
		if out, err := git(ctx, dir, args...); err != nil {
			return fmt.Errorf("git: %w\n%s", err, out)
		}
	}
	if head, err := git(ctx, dir, "rev-parse", "HEAD"); err != nil || head != p.commit {
		return fmt.Errorf("%s has commit %q instead of %s", dir, head, p.commit)
	}
	return nil
}

// git never uses another repository, such as one that dir is in.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	own := filepath.Join(dir, ".git")
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_DIR="+own, "GIT_WORK_TREE="+dir, "GIT_INDEX_FILE="+filepath.Join(own, "index"), "GIT_TERMINAL_PROMPT=0")
	out, err := child.Output(ctx, cmd)
	return strings.TrimSpace(out), err
}

func (p *Program) configure(ctx context.Context, dir string) (string, error) {
	build := filepath.Join(dir, "build")
	cmd := exec.Command("cmake", append([]string{"-S", dir, "-B", build, "-DCMAKE_BUILD_TYPE=Debug", "-DCMAKE_C_FLAGS_DEBUG=-g -O0", "-DCMAKE_CXX_FLAGS_DEBUG=-g -O0", "-DCMAKE_EXPORT_COMPILE_COMMANDS=ON"}, p.options...)...)
	if out, err := child.Output(ctx, cmd); err != nil {
		return "", fmt.Errorf("cmake: %w\n%s", err, strings.TrimSpace(out))
	}
	return build, nil
}

// Suggest leaves out the edits that were made already.
func (p *Program) Suggest(dir string) string {
	var out strings.Builder
	for _, e := range p.Edits {
		path := filepath.Join(dir, e.File)
		b, _ := os.ReadFile(path)
		before, function, ok := strings.Cut(string(b), e.In)
		function, _, _ = strings.Cut(function, "\n}")
		head, _, found := strings.Cut(function, e.Old)
		if !ok || !found {
			continue
		}
		line := 1 + strings.Count(before+e.In+head, "\n")
		fmt.Fprintf(&out, "\n%s:%d  %s\n  - %s\n  + %s", path, line, e.Effect, e.Old, e.New)
	}
	return out.String()
}
