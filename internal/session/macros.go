package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// macros tells how the compiler's own macros come out as in the build, though
// hotcraft adds options.
type macros struct {
	options []string
	other   []string // those that can't
}

type asked struct {
	*turn
	*macros
}

var ofPosition = []string{"__PIC__", "__PIE__", "__pic__", "__pie__", "__AARCH64_CMODEL_SMALL__"}

// macros asks the compiler, in front, because a save may wait for the answer.
func (s *Session) macros(ctx context.Context, e *compdb.Entry) (macros, error) {
	ctx = context.WithValue(context.WithValue(ctx, inFront{}, true), rushed{}, nil)
	build, own := e.Macros(false), e.Macros(true)
	v, _ := s.predefined.LoadOrStore(fmt.Sprintf("%q %q", build, own), &asked{turn: newTurn()})
	a := v.(*asked)
	if _, err := a.take(ctx); err != nil {
		return macros{}, err
	}
	defer a.leave()
	if a.macros != nil {
		return *a.macros, nil
	}
	var out [2]string
	var errs [2]error
	var wg sync.WaitGroup
	for i, args := range [][]string{build, own} {
		wg.Go(func() { out[i], errs[i] = s.exec(ctx, e.Dir, args) })
	}
	wg.Wait()
	m := macros{other: ofPosition}
	for _, err := range errs {
		if ctx.Err() != nil || errors.Is(err, errSlow) {
			return m, cmp.Or(err, context.Cause(ctx))
		}
	}
	if errs[0] == nil && errs[1] == nil {
		m = differing(defined(out[0]), defined(out[1]))
	}
	a.macros = &m
	return m, nil
}

func differing(build, own map[string]string) (m macros) {
	all := maps.Clone(own)
	maps.Copy(all, build)
	for _, n := range slices.Sorted(maps.Keys(all)) {
		was, is := build[n]
		now, has := own[n]
		switch {
		case is == has && was == now:
			continue
		case !slices.Contains(ofPosition, n):
			m.other = append(m.other, n)
			continue
		case has:
			m.options = append(m.options, "-U"+n)
		}
		if is {
			m.options = append(m.options, "-D"+n+"="+was)
		}
	}
	return m
}

func defined(out string) map[string]string {
	all := map[string]string{}
	for l := range strings.Lines(out) {
		if d, ok := strings.CutPrefix(strings.TrimSpace(l), "#define "); ok {
			n, v, _ := strings.Cut(d, " ")
			all[n] = v
		}
	}
	return all
}

// compiler runs the compiler for an entry, with the macros that the build has.
func (s *Session) compiler(ctx context.Context, e *compdb.Entry, args []string) error {
	more, err := s.more(ctx, e)
	if err == nil {
		_, err = s.exec(ctx, e.Dir, slices.Insert(slices.Clone(args), len(e.Compiler()), more...))
	}
	return err
}

// more returns the options that depend on the compiler.
func (s *Session) more(ctx context.Context, e *compdb.Entry) ([]string, error) {
	m, err := s.macros(ctx, e)
	if err != nil {
		return nil, err
	}
	clang, err := s.isClang(ctx, e)
	if err != nil || clang {
		return m.options, err
	}
	more := slices.Clone(m.options)
	if e.Alters() {
		more = append(more, "-fno-semantic-interposition")
	}
	if runtime.GOARCH == "arm64" && !e.Exact && e.Optimised() != "" {
		more = append(more, compdb.NoSharing) // the program's functions may not be what it takes them for
	}
	if !e.Exact {
		more = append(more, "-fmerge-constants") // without -O, nothing says where one string ends
	}
	return more, nil
}

// sameMacros returns an error if one of the files names a macro that is
// different in the build.
func (s *Session) sameMacros(ctx context.Context, e *compdb.Entry, files []string) error {
	m, err := s.macros(ctx, e)
	if err != nil {
		return err
	}
	return m.sees(e.Source, files)
}

func (m macros) sees(source string, files []string) error {
	if len(m.other) == 0 {
		return nil
	}
	name := regexp.MustCompile(`\b(` + strings.Join(m.other, "|") + `)\b`)
	for _, f := range append([]string{source}, files...) {
		b, _ := os.ReadFile(f)
		if n := name.Find(b); n != nil {
			return &link.Restart{Reasons: []string{fmt.Sprintf("%s uses %s, which hcc can't make the same as in the build", filepath.Base(f), n)}}
		}
	}
	return nil
}
