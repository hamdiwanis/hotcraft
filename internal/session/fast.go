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
	"syscall"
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

// settled is how long a file has to stay unchanged before the compiler reads it.
const settled = 50 * time.Millisecond

const changedMeanwhile = "its files changed meanwhile"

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
	united  map[string]*united
}

// refusal is what a fast compile didn't work for.
type refusal struct {
	preamble string
	headers  []string
	stamp    string
}

// startFaster begins to prepare faster compiles, unless another program of the
// group did.
func (s *Session) startFaster(all bool) {
	f := s.quick()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next != nil {
		return
	}
	f.all = all
	f.ctx, f.stop = context.WithCancel(context.Background())
	f.next = make(chan job, 1024)
	f.ready, f.queued, f.refused, f.united = map[string]*fast{}, map[string]bool{}, map[string]refusal{}, map[string]*united{}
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
				prepare := s.precompile
				file, names := u.parts()
				if file != nil {
					prepare = func(u *unit) (bool, string, error) { return s.unite(u, file, names) }
				}
				done, why, err := prepare(u)
				for tries := 1; why == changedMeanwhile && tries < 3; tries++ {
					select {
					case <-f.ctx.Done():
						return
					case <-time.After(settled):
					}
					done, why, err = prepare(u)
				}
				if s.Notice == nil || f.ctx.Err() != nil {
					continue
				}
				if of := filepath.Base(u.Source); file != nil {
					switch part := filepath.Base(latest(names)[0]); {
					case err != nil:
						s.Notice(fmt.Sprintf("saves of %s compile all of %s: %v", part, of, err))
					case why != "":
						s.Notice(fmt.Sprintf("saves of %s compile all of %s for now: %s", part, of, why))
					case done:
						s.Notice(fmt.Sprintf("saves of %s compile only its part of %s now, which was prepared in %v", part, of, time.Since(t).Round(time.Millisecond)))
					}
				} else if err != nil {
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

// prepares reports whether every source gets its faster compile at once.
func (f *faster) prepares() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.all
}

// speedUp prepares the faster compile of a source, unless it's there already.
func (s *Session) speedUp(u *unit) {
	f := s.quick()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next != nil && !f.queued[u.key] {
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
		if _, names := u.parts(); names != nil {
			return at(latest(names)[0]).changed
		}
		return at(u.Source).changed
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
	found, _ := s.found(&u.Entry, append([]string{u.Source}, f.all...), time.Now())
	if err != nil || missing(f.header) || compdb.Preamble(string(b)) != f.preamble || stamp(f.all) != f.stamp || found != f.found {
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
	if g := s.quick().united[u.key]; g != nil {
		os.RemoveAll(g.dir)
	}
	delete(s.quick().united, u.key)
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
			fmt.Fprintln(&b, f, fi.Size(), fi.ModTime().UnixNano(), inode(fi.Sys().(*syscall.Stat_t)))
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
	var normal compiled
	var dir string
	refuse := func(format string, args ...any) (bool, string, error) {
		if dir != "" && missing(dir) {
			return false, "somebody deleted hcc's temporary files", nil
		}
		h := slices.DeleteFunc(slices.Clone(normal.all), func(d string) bool { return d == u.Source })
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
	if why := s.astray(&u.Entry, []string{u.Source}); why != "" {
		return false, why, nil
	}

	if dir, err = folder(s.tmp, "p"); err != nil {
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
	var nerr, eerr error
	var expanded []byte
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		normal, nerr = s.compileWith(q.ctx, u, nil, "", "")
	}()
	go func() {
		defer wg.Done()
		out := filepath.Join(dir, "p.i")
		if eerr = s.compiler(q.ctx, &u.Entry, u.Expand(f.header, out, f.clang)); eerr == nil {
			expanded, eerr = os.ReadFile(out)
			os.Remove(out)
		}
	}()
	deps := filepath.Join(dir, "p.d")
	args, out := u.Precompile(f.header, deps, f.clang)
	perr := s.compiler(q.ctx, &u.Entry, args)
	wg.Wait()
	if perr == nil {
		f.deps, f.all, perr = s.deps(deps, &u.Entry)
	}
	f.stamp = stamp(f.all)
	changing := func() bool {
		return stamp(f.all) != f.stamp || slices.ContainsFunc(f.all, func(d string) bool {
			t := max(at(d).changed, touched(d))
			return t == 0 || t > began.Add(-settled).UnixNano()
		})
	}
	open := compdb.Open(expanded)
	expanded = nil
	for range 3 {
		if nerr != nil {
			return false, "it doesn't compile now", nil
		}
		if perr != nil {
			return refuse("its headers can't be precompiled: %s", first(perr))
		}
		if eerr != nil {
			return refuse("its headers can't be preprocessed: %s", first(eerr))
		}
		if open != "" {
			return refuse("%s goes on after its headers", open)
		}
		if why := s.astray(&u.Entry, f.all); why != "" {
			return refuse("%s", why)
		}
		c, err := s.compileWith(q.ctx, u, f, string(src), "")
		if changing() {
			return false, changedMeanwhile, nil
		}
		if errors.As(err, new(astray)) {
			return refuse("%v", err)
		}
		if err != nil {
			return refuse("it doesn't compile with precompiled headers: %s", first(err))
		}
		latest := stamp([]string{u.Source})
		again, err := os.ReadFile(u.Source)
		if err != nil || compdb.Preamble(string(again)) != pre {
			return false, changedMeanwhile, nil
		}
		if latest != saved { // even if a second save has undone the first
			src, saved = again, latest
			normal, nerr = s.compileWith(q.ctx, u, nil, "", "")
			continue
		}
		if other := onlyOne(merge(normal.all, []string{u.Source}), c.all); other != "" {
			return refuse("only one way of compiling it reads %s", other)
		}
		pairs, why := obj.Same(normal.file, c.file)
		if why == "" && len(pairs) > 0 && !f.clang {
			why = slices.Min(slices.Collect(maps.Keys(pairs))) + " differs"
		}
		if why == "" && f.clang {
			var same bool
			if same, err = s.sameTokens(u, f, src, dir); err != nil {
				return refuse("it can't be preprocessed: %s", first(err))
			} else if changing() || stamp([]string{u.Source}) != saved {
				return false, changedMeanwhile, nil
			} else if !same {
				why = "the preprocessed text differs"
			}
		}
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
		if f.found, ok = s.found(&u.Entry, append([]string{u.Source}, f.all...), began); !ok {
			return false, changedMeanwhile, nil
		}
		f.used = time.Now()
		if fi, err := os.Stat(out); err == nil {
			f.size = fi.Size()
		}
		s.keep(u, f)
		return true, "", nil
	}
	return false, changedMeanwhile, nil
}

// sameTokens compares what the compiler reads both ways.
func (s *Session) sameTokens(u *unit, f *fast, src []byte, dir string) (bool, error) {
	rest, a, b := filepath.Join(dir, filepath.Base(u.Source)), filepath.Join(dir, "a.i"), filepath.Join(dir, "b.i")
	defer func() {
		for _, o := range []string{rest, a, b} {
			os.Remove(o)
		}
	}()
	if err := os.WriteFile(rest, []byte(u.Rest(string(src), f.preamble)), 0o600); err != nil {
		return false, err
	}
	if err := errors.Join(s.compiler(s.quick().ctx, &u.Entry, u.Preprocess(a)), s.compiler(s.quick().ctx, &u.Entry, u.ExpandWith(f.header, rest, b, f.clang))); err != nil {
		return false, err
	}
	was, err := os.ReadFile(a)
	is, oerr := os.ReadFile(b)
	return compdb.SameTokens(was, is), errors.Join(err, oerr)
}

// astray is why a compile with precompiled headers may be wrong.
type astray string

func (a astray) Error() string { return string(a) }

// onlyOne returns a file that is only in one of the lists, or "". Some versions of Apple's
// clang name the settings of the SDK for one way of compiling and not for the other.
func onlyOne(a, b []string) string {
	for _, l := range [2][2][]string{{a, b}, {b, a}} {
		for _, f := range l[0] {
			if !slices.Contains(l[1], f) && filepath.Base(f) != "SDKSettings.json" {
				return f
			}
		}
	}
	return ""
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
