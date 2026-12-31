package partial

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// In CMake's Makefiles, each target has a folder NAME.dir with a Makefile of its own.
type makefiles struct {
	ctx       context.Context
	dir, tool string
	say       func(string)

	targets []string          // their folders, in dir
	makes   map[string]*step  // what a target links
	target  map[string]string // the target that makes a program or library
}

func (m *makefiles) make(args ...string) *exec.Cmd {
	return exec.Command(m.tool, append([]string{"-C", m.dir, "--no-print-directory"}, args...)...)
}

func (m *makefiles) refresh() error {
	m.wait()
	return show(m.ctx, m.make("cmake_check_build_system"))
}

func (m *makefiles) steps(string) (map[string]*step, error) {
	b, err := os.ReadFile(filepath.Join(m.dir, "CMakeFiles", "TargetDirectories.txt"))
	if err != nil {
		return nil, err
	}
	m.targets, m.makes, m.target = nil, map[string]*step{}, map[string]string{}
	out := map[string]*step{}
	for l := range strings.Lines(string(b)) {
		t, err := filepath.Rel(m.dir, strings.TrimSpace(l))
		if err != nil {
			continue
		}
		m.targets = append(m.targets, t)
		b, _ := os.ReadFile(filepath.Join(m.dir, t, "link.txt"))
		for p, s := range steps(filepath.Join(m.dir, t, "../.."), strings.Split(string(b), "\n")) {
			out[p], m.makes[t], m.target[p] = s, s, t
		}
	}
	return out, nil
}

func (m *makefiles) wait() {
	for told := false; busy(m.dir) && m.ctx.Err() == nil; pause(m.ctx) {
		if !told {
			told = true
			m.say("a build is running in " + m.dir + "; waiting for its end")
		}
	}
}

var after = regexp.MustCompile(`(?m)^(\S+\.dir)/all: (\S+\.dir)/all$`)

// What a target depends on comes first, as in a full build: it may generate sources.
func (m *makefiles) build(paths []string) error {
	m.wait()
	b, err := os.ReadFile(filepath.Join(m.dir, "CMakeFiles", "Makefile2"))
	if err != nil {
		return err
	}
	needs := map[string][]string{}
	for _, l := range after.FindAllStringSubmatch(string(b), -1) {
		needs[l[1]] = append(needs[l[1]], l[2])
	}
	var whole, all []string
	files := map[string][]string{}
	for _, p := range paths {
		if t := m.target[p]; t != "" {
			whole = append(whole, t+"/all")
			continue
		}
		rel, _ := filepath.Rel(m.dir, p)
		t, _, _ := strings.Cut(rel, ".dir/")
		if t += ".dir"; !slices.Contains(m.targets, t) {
			return fmt.Errorf("no target of the project makes %s", p)
		}
		files[t] = append(files[t], rel)
	}
	var rules strings.Builder
	seen := map[string]bool{}
	var visit func(t string)
	visit = func(t string) {
		if seen[t] {
			return
		}
		seen[t] = true
		s := m.makes[t]
		if files[t] == nil && (s != nil && s.kind == program || !exists(filepath.Join(m.dir, t, "flags.make"))) {
			whole = append(whole, t+"/all")
			return
		}
		for _, n := range needs[t] {
			visit(n)
		}
		all = append(all, t)
		own := filepath.Join(t, "build.make")
		fmt.Fprintf(&rules, "%s: %s\n", t, strings.Join(needs[t], " "))
		if b, _ := os.ReadFile(filepath.Join(m.dir, own)); files[t] != nil || strings.Contains(string(b), "\n"+t+"/depend: ") {
			fmt.Fprintf(&rules, "\t@+$(MAKE) -f %s %s/depend\n", own, t)
		}
		if files[t] != nil {
			fmt.Fprintf(&rules, "\t@+$(MAKE) -f %s %s\n", own, strings.Join(files[t], " "))
		}
	}
	for t := range files {
		visit(t)
	}
	if runtime.GOOS == "darwin" {
		for _, t := range slices.Concat(slices.Collect(maps.Keys(files)), whole) {
			m.outdate(strings.TrimSuffix(t, "/all"))
		}
	}
	jobs := fmt.Sprintf("-j%d", runtime.NumCPU())
	if len(whole) > 0 {
		if err := show(m.ctx, m.make(append([]string{jobs, "-f", "CMakeFiles/Makefile2"}, whole...)...)); err != nil {
			return err
		}
	}
	cmd := m.make(jobs, "-f", "-")
	cmd.Stdin = strings.NewReader("all: " + strings.Join(all, " ") + "\n.PHONY: all " + strings.Join(slices.Sorted(maps.Keys(seen)), " ") + "\n" + rules.String())
	return show(m.ctx, cmd)
}

// outdate makes files older that a target has to make again, but make doesn't: on macOS, it
// takes a source that was saved in the second of its compile for an old one.
func (m *makefiles) outdate(t string) {
	var lists []string
	filepath.WalkDir(filepath.Join(m.dir, t), func(p string, e fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".o.d") {
			lists = append(lists, p)
		}
		return nil
	})
	older := func(p string, second time.Time) bool {
		return os.Chtimes(p, time.Time{}, second.Add(-time.Second)) == nil
	}
	var again time.Time
	for _, l := range lists {
		o := strings.TrimSuffix(l, ".d")
		fi, err := os.Stat(o)
		if err != nil {
			continue
		}
		made := fi.ModTime()
		if slices.ContainsFunc(compdb.Deps(l, filepath.Join(m.dir, t, "../..")), func(f string) bool {
			fi, err := os.Stat(f)
			return err == nil && fi.ModTime().After(made) && fi.ModTime().Unix() == made.Unix()
		}) && older(o, made) {
			again = made
		}
	}
	for p, of := range m.target {
		if !again.IsZero() && of == t {
			older(p, again)
		}
	}
}
