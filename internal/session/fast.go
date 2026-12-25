package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Most of a C++ compile goes into the headers. The compiler can load them
// precompiled, which hotcraft prepares in the background, one file at a time,
// for the sources that are being edited. A source uses it once both ways of
// compiling it have given the same result.

// maxFast is how much disk space the precompiled headers may take.
const maxFast = 1 << 30

// fast is what a source's faster compile needs.
type fast struct {
	preamble string // the part of the source it stands for
	header   string
	clang    bool
	deps     []string // headers in it
	all      []string // also the system's
	stamp    string
	found    [sha256.Size]byte   // of the places for headers
	pairs    map[string]obj.Pair // functions that come out differently this way
	missing  layout.Types        // types that the compiler leaves out this way
	size     int64
	used     time.Time
}

type job struct {
	*Session
	*unit
}

type faster struct {
	ctx  context.Context
	stop func()
	wg   sync.WaitGroup
	next chan job
	all  bool

	mu      sync.Mutex
	ready   map[string]*fast // by the unit's key, as are the others
	queued  map[string]bool
	refused map[string]refusal
}

// refusal is what a fast compile didn't work for.
type refusal struct {
	preamble string
	headers  []string
	stamp    string
}

func (s *Session) startFaster() {
	f := s.quick()
	f.ctx, f.stop = context.WithCancel(context.Background())
	f.next = make(chan job, 1024)
	f.ready, f.queued, f.refused = map[string]*fast{}, map[string]bool{}, map[string]refusal{}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			select {
			case <-f.ctx.Done():
				return
			case j := <-f.next:
				s, u := j.Session, j.unit
				f.mu.Lock()
				delete(f.queued, u.key)
				f.mu.Unlock()
				t := time.Now()
				done, why, err := s.precompile(u)
				if s.Notice == nil || f.ctx.Err() != nil {
					continue
				}
				if err != nil {
					s.Notice(fmt.Sprintf("saves of %s take the normal compile: %v", filepath.Base(u.Source), err))
				} else if why != "" {
					s.Notice(fmt.Sprintf("saves of %s take the normal compile for now: %s", filepath.Base(u.Source), why))
				} else if done {
					s.Notice(fmt.Sprintf("saves of %s are faster now: its headers were precompiled in %v", filepath.Base(u.Source), time.Since(t).Round(time.Millisecond)))
				}
			}
		}
	}()
}

// speedUp prepares the faster compile of a source, unless it's there already.
func (s *Session) speedUp(u *unit) {
	f := s.quick()
	if f.next == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.queued[u.key] {
		select {
		case f.next <- job{s, u}:
			f.queued[u.key] = true
		default: // the next save asks again
		}
	}
}

// speedUpFirst starts with the source that changed last: it's likely to be
// the next one too.
func (s *Session) speedUpFirst(all bool) {
	units := slices.Clone(s.units)
	changed := func(u *unit) int64 {
		if fi, err := os.Stat(u.Source); err == nil {
			return fi.ModTime().UnixNano()
		}
		return 0
	}
	slices.SortStableFunc(units, func(a, b *unit) int { return int(min(max(changed(b)-changed(a), -1), 1)) })
	for i, u := range units {
		if i == 0 || all {
			u.edited = true
			s.speedUp(u)
		}
	}
}

// usable returns the unit's fast compile, if it still fits the source and the
// headers, and the source.
func (s *Session) usable(u *unit) (*fast, string) {
	s.quick().mu.Lock()
	f := s.quick().ready[u.key]
	s.quick().mu.Unlock()
	if f == nil {
		return nil, ""
	}
	b, err := os.ReadFile(u.Source)
	found, _ := s.found(&u.Entry, append([]string{u.Source}, f.deps...), time.Now())
	if err != nil || compdb.Preamble(string(b)) != f.preamble || stamp(f.deps) != f.stamp || found != f.found {
		s.forget(u, f)
		return nil, ""
	}
	s.quick().mu.Lock()
	f.used = time.Now()
	s.quick().mu.Unlock()
	return f, string(b)
}

func (s *Session) forget(u *unit, f *fast) {
	s.quick().mu.Lock()
	defer s.quick().mu.Unlock()
	if s.quick().ready[u.key] == f {
		delete(s.quick().ready, u.key)
		os.RemoveAll(filepath.Dir(f.header))
	}
}

// drop forgets a unit that the program doesn't have anymore.
func (s *Session) drop(u *unit) {
	s.quick().mu.Lock()
	f := s.quick().ready[u.key]
	delete(s.quick().refused, u.key)
	s.quick().mu.Unlock()
	s.lose(func(r *result) bool { return r.u == u })
	if f != nil {
		s.forget(u, f)
	}
}

// stamp changes when one of the files does.
func stamp(files []string) string {
	var b strings.Builder
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			fmt.Fprintln(&b, f, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return b.String()
}

// precompile makes the unit's fast compile and tries it. It reports false if
// there was nothing to do, or why the next save has to ask again.
func (s *Session) precompile(u *unit) (done bool, why string, err error) {
	saved := stamp([]string{u.Source})
	src, err := os.ReadFile(u.Source)
	if err != nil {
		return false, "it can't be read", nil
	}
	pre := compdb.Preamble(string(src))
	if f, _ := s.usable(u); f != nil {
		return false, "", nil
	}
	q := s.quick()
	q.mu.Lock()
	r, ok := q.refused[u.key]
	q.mu.Unlock()
	if ok && r.preamble == pre && r.stamp == stamp(r.headers) {
		return false, "", nil
	}
	const changed = "its files changed meanwhile"
	var normal compiled
	refuse := func(format string, args ...any) (bool, string, error) {
		h := slices.DeleteFunc(slices.Clone(normal.deps), func(d string) bool { return d == u.Source })
		q.mu.Lock()
		q.refused[u.key] = refusal{pre, h, stamp(h)}
		q.mu.Unlock()
		return false, "", fmt.Errorf(format, args...)
	}

	switch {
	case u.PCH != "":
		return refuse("the project precompiles its headers itself")
	case u.Modular:
		return refuse("it uses modules")
	case !u.Precompilable():
		return refuse("its command leaves no room for precompiled headers")
	}
	if pre == "" {
		return refuse("it doesn't start with headers")
	}

	dir, err := os.MkdirTemp(s.tmp, "p")
	if err != nil {
		return false, "", err
	}
	defer func() {
		if !done {
			os.RemoveAll(dir)
		}
	}()
	began := time.Now()
	f := &fast{preamble: pre, header: filepath.Join(dir, u.HeaderName())}
	if f.clang, err = s.isClang(q.ctx, &u.Entry); err != nil {
		return refuse("%v", err)
	}
	if f.clang && strings.Contains(dir, "=") {
		return refuse("clang can't rename the files in %s because of the =", dir)
	}
	if err := os.WriteFile(f.header, []byte(s.first()+u.Header(pre)), 0o600); err != nil {
		return false, "", err
	}

	// The normal compile, to compare with, runs at the same time.
	var nerr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		normal, nerr = s.compileWith(q.ctx, u, nil, "", "")
	}()
	deps := filepath.Join(dir, "p.d")
	args, out := u.Precompile(f.header, deps, f.clang)
	perr := s.compiler(q.ctx, &u.Entry, args)
	wg.Wait()
	f.deps, f.all = s.deps(deps, &u.Entry)
	f.stamp = stamp(f.deps)
	changing := func() bool {
		return stamp(f.deps) != f.stamp || slices.ContainsFunc(f.deps, func(d string) bool {
			fi, err := os.Stat(d)
			return err != nil || fi.ModTime().After(began.Add(-50*time.Millisecond))
		})
	}
	for range 3 {
		if nerr != nil {
			return false, "it doesn't compile now", nil
		}
		if perr != nil {
			return refuse("its headers can't be precompiled: %s", first(perr))
		}
		c, err := s.compileWith(q.ctx, u, f, string(src), "")
		if changing() {
			return false, changed, nil
		}
		if err != nil {
			return refuse("it doesn't compile with precompiled headers: %s", first(err))
		}
		latest := stamp([]string{u.Source})
		again, err := os.ReadFile(u.Source)
		if err != nil || compdb.Preamble(string(again)) != pre {
			return false, changed, nil
		}
		if latest != saved { // even if a second save has undone the first
			src, saved = again, latest
			normal, nerr = s.compileWith(q.ctx, u, nil, "", "")
			continue
		}
		pairs, why := obj.Same(normal.file, c.file)
		if why == "" && u.Optimised() != "" && (len(pairs) > 0 || !maps.Equal(normal.file.Vars, c.file.Vars)) {
			why = "the optimised code differs"
		}
		if why == "" {
			if d := append(layout.Changed(normal.types, c.types), layout.Changed(c.types, normal.types)...); len(d) > 0 {
				why = "the layout of " + d[0] + " differs"
			}
		}
		if why != "" {
			return refuse("precompiled headers change the result: %s", why)
		}
		f.pairs, f.missing = pairs, layout.Types{}
		for n, l := range normal.types {
			if _, ok := c.types[n]; !ok {
				f.missing[n] = l
			}
		}
		var ok bool
		if f.found, ok = s.found(&u.Entry, append([]string{u.Source}, f.deps...), began); !ok {
			return false, changed, nil
		}
		f.used = time.Now()
		if fi, err := os.Stat(out); err == nil {
			f.size = fi.Size()
		}
		s.keep(u, f)
		return true, "", nil
	}
	return false, changed, nil
}

// keep makes room for a fast compile and offers it to the next save.
func (s *Session) keep(u *unit, f *fast) {
	q := s.quick()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ready[u.key] = f
	for {
		var total int64
		var oldest string
		for v, g := range q.ready {
			total += g.size
			if v != u.key && (oldest == "" || g.used.Before(q.ready[oldest].used)) {
				oldest = v
			}
		}
		if total <= maxFast || oldest == "" {
			return
		}
		os.RemoveAll(filepath.Dir(q.ready[oldest].header))
		delete(q.ready, oldest)
	}
}

func (s *Session) isClang(ctx context.Context, u *compdb.Entry) (bool, error) {
	c := u.Compiler()
	k := strings.Join(c, " ")
	if is, ok := s.clang.Load(k); ok {
		return is.(bool), nil
	}
	cmd := child.Alone(exec.Command(c[0], append(slices.Clone(c[1:]), "--version")...))
	var out strings.Builder
	cmd.Dir, cmd.Stdout = u.Dir, &out
	if err := child.Run(ctx, cmd); err != nil {
		return false, fmt.Errorf("%s --version: %w", strings.Join(c, " "), err)
	}
	is := strings.Contains(out.String(), "clang")
	s.clang.Store(k, is)
	return is, nil
}

// exec runs a compiler until ctx ends. If nobody waits for it, it has a low
// priority, not to slow down a save or the program.
func (s *Session) exec(ctx context.Context, dir string, args []string) (string, error) {
	var wanted <-chan struct{}
	if !isInFront(ctx) {
		args, wanted = append([]string{"nice", "-n", "10"}, args...), rushOf(ctx).wanted()
	}
	if limit := s.settings.CompileLimit; limit > 0 {
		var cancel func()
		ctx, cancel = context.WithTimeoutCause(ctx, limit, errSlow)
		defer cancel()
	}
	cmd := child.Alone(exec.Command(args[0], args[1:]...))
	cmd.Dir = dir
	cmd.Env = append(plain(cmd.Environ()), "TMPDIR="+s.tmp) // it doesn't clean up when it's stopped
	out, err := child.Patient(ctx, cmd, wanted)
	switch {
	case err == nil:
		return out, nil
	case wanted != nil && errors.Is(err, errSlow):
		return "", child.ErrStarved // or it hangs, which the next try finds out
	case ctx.Err() != nil && errors.Is(err, context.Cause(ctx)), errors.Is(err, child.ErrStarved):
		return "", err
	case out == "":
		return "", fmt.Errorf("%s: %w", args[0], err)
	}
	return "", &CompileError{Output: full(strings.TrimSpace(out), dir), Dir: dir}
}

var inFile = regexp.MustCompile(`(?m)^(In file included from | +from |)([^\s/:][^:\n]*)(:)`)

// full gives the files that a compiler's message names their full names.
func full(out, dir string) string {
	return inFile.ReplaceAllStringFunc(out, func(l string) string {
		m := inFile.FindStringSubmatch(l)
		path := filepath.Join(dir, m[2])
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			return l
		}
		return m[1] + path + m[3]
	})
}

// first returns the first line of an error.
func first(err error) string {
	l, _, _ := strings.Cut(err.Error(), "\n")
	return l
}
