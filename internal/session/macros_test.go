package session

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// What a source sees of the compiler's macros is the same in the build and in
// each of hotcraft's compiles.
func TestMacros(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"a.cpp", "a.c"} {
		cc := cmp.Or(os.Getenv("CXX"), "c++")
		if src == "a.c" {
			cc = cmp.Or(os.Getenv("CC"), "cc")
		}
		for _, options := range []string{"", "-fpie", "-fPIE", "-fpic", "-fPIC", "-fno-pie", "-fno-pic", "-U__PIE__", "-O2", "-O2 -fno-pie", "-fsanitize=undefined"} {
			t.Run(src+options, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				os.WriteFile(filepath.Join(dir, src), []byte("#include <stddef.h>\n"), 0o600)
				e := &compdb.Entry{Dir: dir, Source: filepath.Join(dir, src), Args: slices.Concat([]string{cc}, strings.Fields(options), []string{"-Wall", "-Werror", "-I", "inc", "-c", src, "-o", "a.o"})}
				s := &Session{tmp: t.TempDir()}
				clang, err := s.isClang(t.Context(), e)
				if err != nil {
					t.Fatal(err)
				}
				see := func(args []string) map[string]string {
					t.Helper()
					cmd := exec.Command(args[0], append(slices.Clone(args[1:]), "-E", "-dM", "-o", "-")...)
					cmd.Dir = dir
					out, err := cmd.Output()
					if err != nil {
						t.Fatalf("%v: %v", args, err)
					}
					return defined(string(out))
				}
				m, err := s.macros(t.Context(), e)
				if err != nil {
					t.Fatal(err)
				}
				if len(m.other) > 0 {
					t.Errorf("%v are different", m.other)
				}
				build := see(append(slices.Concat([]string{cc}, strings.Fields(options)), src))
				own := see(slices.Insert(slices.Clone(e.List(os.DevNull)[:len(e.List(os.DevNull))-4]), 1, append(m.options, src)...))
				for _, n := range ofPosition {
					if build[n] != own[n] {
						t.Errorf("%s is %q in the build, and %q with %v", n, build[n], own[n], m.options)
					}
				}
				if e.Optimised() != "" && len(m.options) > 0 || runtime.GOOS == "darwin" && len(m.options) > 0 {
					t.Errorf("needless options: %v", m.options)
				}
				if err := s.compiler(t.Context(), e, e.Command(filepath.Join(dir, "b.o"), filepath.Join(dir, "b.d"))); err != nil {
					t.Error(err)
				}
				if !strings.Contains(e.Alone(clang, m.options...), strings.Join(m.options, " ")) {
					t.Error(e.Alone(clang, m.options...))
				}
			})
		}
	}
}

func TestOtherMacros(t *testing.T) {
	m := differing(map[string]string{"A": "1", "B": "2", "__PIC__": "1", "__PIE__": "1"}, map[string]string{"A": "1", "C": "", "__PIC__": "2", "__pic__": "2"})
	if want := []string{"-U__PIC__", "-D__PIC__=1", "-D__PIE__=1", "-U__pic__"}; !slices.Equal(m.options, want) {
		t.Errorf("options %q, want %q", m.options, want)
	}
	if !slices.Equal(m.other, []string{"B", "C"}) {
		t.Errorf("others %q", m.other)
	}
	dir := t.TempDir()
	src, h := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.h")
	os.WriteFile(src, []byte("int BC, _B;\n"), 0o600)
	os.WriteFile(h, []byte("int c;\n"), 0o600)
	if err := m.sees(src, []string{h}); err != nil {
		t.Error(err)
	}
	os.WriteFile(h, []byte("#ifdef C\n#endif\n"), 0o600)
	if err := m.sees(src, []string{h}); err == nil || !strings.Contains(err.Error(), "a.h uses C, which hcc can't make the same as in the build") {
		t.Error(err)
	}

	// A compiler that doesn't answer.
	s := &Session{tmp: t.TempDir()}
	if m, err := s.macros(t.Context(), &compdb.Entry{Dir: dir, Source: src, Args: []string{"false", "-c", src}}); err != nil || !slices.Equal(m.other, ofPosition) {
		t.Errorf("%+v %v", m, err)
	}
}

// A save may wait for what a compile in the background has asked, and a
// question that was stopped has no answer.
func TestMacrosInBackground(t *testing.T) {
	s, dir := starving(t, "a.c")
	e := &s.units[0].Entry
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := s.macros(stopped, e); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	if err := s.compiler(stopped, e, e.Command(filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d"))); !errors.Is(err, context.Canceled) {
		t.Errorf("it compiled without an answer: %v", err)
	}
	background, _ := withRush(t.Context())
	ctx, end := context.WithTimeout(background, 20*time.Second)
	defer end()
	if m, err := s.macros(ctx, e); err != nil || len(m.other) > 0 {
		t.Errorf("%+v %v", m, err)
	}
}
