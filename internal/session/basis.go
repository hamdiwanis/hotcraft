package session

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// basis compiles the program's sources as they were when it was read, while it
// runs already. Learn hands the results to the session, and only then a save
// can be compared with them.
type basis struct {
	began time.Time // a little earlier: file times are coarse
	scan  *compdb.Scan
	files map[string]version            // sources and headers, as they were then, and where there was none
	texts map[string][]byte             // of those that there were
	gaps  map[*unit]map[string][]string // by folder: where the compiler would take a new file
	dirs  map[string]int64              // when these folders changed
	lacks map[string]string

	units  []*unit // without a result that still holds
	in     []*member
	proof  *proof                       // of the program
	behind map[string][]string          // headers that are newer than a source's object file, but not than the program
	made   map[string]time.Time         // when the build made something of a source
	libs   []func(why map[*unit]string) // fit those that were loaded meanwhile

	mu    sync.Mutex
	next  int     // in units
	again []*unit // whose compile was stopped
	hurry bool
	whole map[string]bool    // whether no macro names a header in this file
	busy  map[*unit]*attempt // what the background compiles
	base  map[*unit]compiled // what the program was built from, if a save went in early
	found map[*unit]compiled
	errs  map[*unit]error

	real    *link.Program // without what those patches changed, as linked; nil if there were none
	early   []*quick
	crashed []crashedIn // meanwhile

	reflecting sync.Mutex
	replicas   []*replica

	ctx  context.Context
	stop func()
	back context.Context // of the compiles in the background
	drop func()
	done chan struct{} // closed when those have ended; nil if there are none
}

// coarse is more than file times are off.
const coarse = 20 * time.Millisecond

func newBasis() *basis {
	t := &basis{began: time.Now().Add(-coarse), files: map[string]version{}, texts: map[string][]byte{}, gaps: map[*unit]map[string][]string{}, dirs: map[string]int64{}, lacks: map[string]string{}, behind: map[string][]string{}, made: map[string]time.Time{}, whole: map[string]bool{}, busy: map[*unit]*attempt{}, base: map[*unit]compiled{}, found: map[*unit]compiled{}, errs: map[*unit]error{}}
	t.ctx, t.stop = context.WithCancel(context.Background())
	t.scan = &compdb.Scan{Read: t.read}
	return t
}

func (t *basis) read(path string) []byte {
	for range 5 {
		v, since := at(path), touched(path)
		b, err := os.ReadFile(path)
		if t.files[path], t.texts[path] = v, b; err != nil {
			delete(t.texts, path)
		} else {
			texts.note(path, v, since, sha256.Sum256(b))
		}
		if v == at(path) && !just(v.changed) {
			break
		}
		time.Sleep(coarse)
	}
	return t.texts[path]
}

// keep returns a basis for units whose results still hold, with only the texts
// that these were made from.
func keep(units []*unit, jobs int) *basis {
	t := newBasis()
	t.units = units
	for _, u := range units {
		maps.Copy(t.files, u.made)
	}
	var mu sync.Mutex
	var all sync.WaitGroup
	turn := make(chan bool, jobs)
	for f, v := range maps.Clone(t.files) {
		all.Go(func() {
			turn <- true
			defer func() { <-turn }()
			if b, err := os.ReadFile(f); err == nil && at(f) == v {
				mu.Lock()
				defer mu.Unlock()
				t.texts[f] = b
			}
		})
	}
	all.Wait()
	maps.DeleteFunc(t.files, func(f string, v version) bool { return t.texts[f] == nil && v != version{} })
	return t
}

// touched returns when a file was changed or put in its place, whatever time it
// has.
func touched(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return inode(fi.Sys().(*syscall.Stat_t)).changed
}

// just reports whether something was changed so lately that its time may not
// tell of another change right after it.
func just(changed int64) bool {
	age := time.Since(time.Unix(0, changed))
	return age >= 0 && age <= coarse
}

// lack notes that there is no such file, or no folder for it, and returns
// which.
func (t *basis) lack(path string) string {
	if at, ok := t.lacks[path]; ok {
		return at
	}
	out := path
	for up := filepath.Dir(path); missing(up); up = filepath.Dir(up) {
		out = up
	}
	if t.lacks[path] = out; !t.known(out) {
		t.files[out] = version{}
	}
	dir := filepath.Dir(out)
	if _, ok := t.dirs[dir]; !ok {
		if t.dirs[dir] = touched(dir); just(t.dirs[dir]) {
			t.dirs[dir] = 0 // to be looked at each time
		}
	}
	return out
}

func (t *basis) known(path string) bool {
	_, ok := t.files[path]
	return ok
}

// same reports whether a compile of a unit still gives what it did when the
// program was read. files are those that it takes.
func (t *basis) same(u *unit, files []string) bool {
	if len(t.changed(files)) > 0 {
		return false
	}
	for dir, gaps := range t.gaps[u] {
		if touched(dir) != t.dirs[dir] && slices.ContainsFunc(gaps, func(f string) bool { return !missing(f) }) {
			return false
		}
	}
	return true
}

// add looks at more units. The latest change comes first: the next one is
// likely to be there too.
func (t *basis) add(units []*unit) {
	for _, u := range units {
		files, absent := t.scan.Headers(&u.Entry)
		u.absent = absent
		gone := slices.DeleteFunc(slices.Clone(u.deps), func(f string) bool { return !missing(f) }) // the program that still runs has it
		u.deps, t.gaps[u] = merge(append(files, u.Binaries()...), gone), map[string][]string{}
		for _, f := range absent {
			f = t.lack(f)
			t.gaps[u][filepath.Dir(f)] = append(t.gaps[u][filepath.Dir(f)], f)
		}
		for _, f := range u.files() {
			if !t.known(f) {
				t.read(f)
			}
		}
	}
	t.units = append(t.units, units...)
	slices.SortStableFunc(t.units, func(a, b *unit) int {
		return int(min(max(t.files[b.Source].changed-t.files[a.Source].changed, -1), 1))
	})
}

// changed returns which files aren't as they were.
func (t *basis) changed(files []string) (out []string) {
	for f, v := range versions(files) {
		if was, ok := t.files[f]; ok && was != v || !ok && v != (version{}) && touched(f) > t.began.UnixNano() {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// Changed returns the files that were saved since the program was read.
func (s *Session) Changed() []string {
	if s.basis == nil {
		return nil
	}
	return s.basis.changed(slices.Collect(maps.Keys(s.basis.texts)))
}

// Learned is closed when Learn has nothing left to wait for. It is nil if there
// is nothing to learn.
func (s *Session) Learned() <-chan struct{} {
	if s.misfit != nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	if s.basis == nil {
		return nil
	}
	return s.basis.done
}

// Knows reports whether nobody has to wait for Learn anymore.
func (s *Session) Knows() bool { return s.basis == nil && s.misfit == nil }

// Left returns how many files Learn still waits for. It may be called at any
// time.
func (s *Session) Left() int {
	if !s.learning.Load() {
		return 0
	}
	return int(s.left.Load())
}

// explore starts to compile in the background.
func (s *Session) explore() {
	t := s.basis
	if t.done != nil {
		return // a script has started the program again
	}
	t.back, t.drop = context.WithCancel(t.ctx)
	t.done = make(chan struct{})
	go func() {
		defer close(t.done)
		s.run(t.back, t)
	}()
}

// Abort stops the compiles in the background. Learn starts them again.
func (s *Session) Abort() {
	if t := s.basis; t != nil && t.done != nil {
		t.drop()
		t.halt(context.Background())
	}
}

func (s *Session) run(ctx context.Context, t *basis) {
	s.shared().again()
	var wg sync.WaitGroup
	for range s.settings.jobs() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := s.fetch(ctx, t); u != nil; u = s.fetch(ctx, t) {
				s.compileOnce(ctx, t, u)
			}
		}()
	}
	wg.Wait()
	s.tidyShelf()
}

func (s *Session) compileOnce(ctx context.Context, t *basis, u *unit) {
	t.mu.Lock()
	j := t.busy[u]
	t.mu.Unlock()
	if j != nil {
		defer close(j.done)
		if ctx == t.back {
			ctx = j.ctx
		}
	}
	c, err := promptly(ctx, func(ctx context.Context) (compiled, error) {
		c, err := s.compileFirst(ctx, t, u)
		if i := slices.IndexFunc(t.in, func(e *member) bool { return e.of == u }); err == nil && i >= 0 {
			_, err = s.proves(ctx, t, t.proof, t.in[i], c)
		}
		return c, err
	})
	c.object = nil
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.busy, u)
	switch {
	case err != nil && j != nil && j.ctx.Err() != nil && t.back.Err() == nil: // whoever stopped it does it
	case err != nil && ctx.Err() != nil:
		t.again = append(t.again, u)
	default:
		if t.found[u] = c; err != nil {
			t.errs[u] = err
		}
	}
}

type attempt struct {
	*rush
	ctx  context.Context
	stop func()
	done chan struct{} // closed at its end
}

func (t *basis) begin(ctx context.Context, u *unit) {
	j := &attempt{done: make(chan struct{})}
	j.ctx, j.stop = context.WithCancel(ctx)
	j.ctx, j.rush = withRush(j.ctx)
	t.busy[u] = j
}

// halt ends the compiles in the background, but not what they have begun: it
// waits for that until ctx ends.
func (t *basis) halt(ctx context.Context) error {
	t.mu.Lock()
	t.hurry = true
	for _, j := range t.busy {
		j.rush.begin()
	}
	t.mu.Unlock()
	if t.done == nil {
		return nil
	}
	select {
	case <-t.done:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (s *Session) fetch(ctx context.Context, t *basis) *unit {
	t.mu.Lock()
	defer t.mu.Unlock()
	s.left.Store(int64(len(t.units) - len(t.found)))
	if ctx.Err() != nil || t.ctx.Err() != nil || t.hurry && ctx == t.back {
		return nil
	}
	for n := len(t.again); n > 0; n = len(t.again) {
		u := t.again[n-1]
		t.again = t.again[:n-1]
		if _, ok := t.found[u]; !ok && t.busy[u] == nil {
			if ctx == t.back {
				t.begin(ctx, u)
			}
			return u
		}
	}
	for t.next < len(t.units) {
		u := t.units[t.next]
		t.next++
		if _, ok := t.found[u]; !ok && t.busy[u] == nil {
			if ctx == t.back {
				t.begin(ctx, u)
			}
			return u
		}
	}
	return nil
}

// compileFirst compiles a unit as it was when the program was read.
func (s *Session) compileFirst(ctx context.Context, t *basis, u *unit) (compiled, error) {
	files := u.files()
	if t.same(u, files) {
		c, err := s.group.Load().compile(ctx, s, u, "", func() (compiled, error) {
			if c, ok := s.fromShelf(ctx, u); ok {
				return c, nil
			}
			return s.compileWith(ctx, u, nil, "", "")
		})
		if err == nil {
			files = append(slices.Clone(c.deps), files...) // it may have missed one that was deleted
		}
		if t.same(u, files) {
			if err == nil {
				files = append(c.deps, u.Source)
			}
			c.made = t.versions(files)
			if err == nil {
				s.store(u, c, c.object, t.began, true) // an undo brings it back
			}
			return c, err
		}
		if hung(err) {
			return compiled{deps: files}, err
		}
	}
	for try := range 3 {
		if t.lost(u, files) {
			break
		}
		m, err := t.reflect(s.tmp, try > 0)
		if err != nil {
			return compiled{deps: files}, err
		}
		if clang, err := s.isClang(ctx, &u.Entry); err != nil || clang && strings.Contains(m.root, "=") {
			break // it can't rename the replica's files
		}
		v := m.unit(u)
		c, err := s.compileWith(ctx, v, nil, "", "")
		if hung(err) || errors.Is(err, child.ErrStarved) {
			return compiled{deps: files}, err
		} else if err != nil {
			if try > 0 {
				break
			}
			continue // a file may have been away for a moment
		}
		if len(t.changed(v.in.real(c.deps))) == 0 {
			c.made = t.versions(append(c.deps, u.Source))
			s.store(u, c, c.object, t.began, true)
			return c, nil
		}
		files = append(v.in.real(c.deps), u.Source)
	}
	what := "it"
	if now := t.changed(files); len(now) > 0 {
		what = filepath.Base(now[0])
	}
	return compiled{deps: files}, fmt.Errorf("%s changed before hcc had compiled %s", what, filepath.Base(u.Source))
}

// lost reports whether nobody knows anymore what a compile took: only the
// compiler has named the files that changed since.
func (t *basis) lost(u *unit, files []string) bool {
	changed := t.changed(files)
	return len(changed) > 0 && t.same(u, nil) && !slices.ContainsFunc(changed, t.known)
}

func (t *basis) versions(files []string) map[string]version {
	out := versions(files)
	for f := range out {
		if v, ok := t.files[f]; ok {
			out[f] = v
		}
	}
	return out
}

// Learn waits until the program's files are compiled as they were when it was
// read, and takes that over. Whatever needs to know the program's code calls it
// first. It fails if one of the files doesn't compile, if it was stopped, or if
// a save went in early that isn't right.
func (s *Session) Learn() (err error) {
	t := s.basis
	if t == nil {
		err, s.misfit = s.misfit, nil
		return err
	}
	s.learning.Store(true)
	defer s.learning.Store(false)
	t.mu.Lock()
	t.hurry = true
	t.mu.Unlock()
	ctx, done := s.despite(), make(chan struct{})
	go func() {
		defer close(done)
		s.run(ctx, t)
		err = cmp.Or(context.Cause(ctx), t.halt(ctx), t.ctx.Err())
	}()
	if s.meanwhile(done); err != nil {
		return err
	}

	why := map[*unit]string{}
	var errs []error
	for _, u := range t.units {
		err := t.errs[u]
		if err != nil || !u.pending { // or that is about the new text
			u.judge(err)
		}
		if err == nil {
			continue
		}
		if u.mistake == nil {
			why[u] = err.Error()
		} else if !u.lib {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		for u := range t.errs {
			delete(t.found, u)
		}
		clear(t.errs)
		t.next, t.hurry, t.done = 0, false, nil
		return join(errs)
	}
	s.basis, s.learned = nil, t
	defer t.close()
	defer s.disk.drop()
	defer func() { s.learned = nil }()
	s.accept(t, why)
	left := s.exe.left()
	late := s.learnProgram(t, why)
	for _, fit := range t.libs {
		fit(why)
	}
	s.units = slices.DeleteFunc(s.units, func(u *unit) bool { return t.errs[u] != nil && u.mistake != nil && !s.part(u) })
	if t.real != nil {
		err = s.confirm(t, left)
	}
	if err == nil && len(late) > 0 {
		err = &link.Restart{Reasons: late}
	}
	for _, u := range t.units {
		u.scanned = t.found[u].file
	}
	mark(s.units, s.modules())
	if s.Conn != nil {
		s.speedUpAll()
	}
	if len(t.early) > 0 {
		s.hold() // the next save tries again
	}
	return err
}

// learnFor is Learn for somebody who can't restart the program. What asks for
// that is kept for the next one who can.
func (s *Session) learnFor() error {
	err := s.Learn()
	if errors.As(err, new(*link.Restart)) {
		s.misfit = err
	}
	return err
}

// Ending says that the program is about to end, so nobody waits for Learn.
func (s *Session) Ending() {
	if s.basis != nil {
		s.basis.stop()
	}
}

func (t *basis) close() {
	t.stop()
	t.halt(context.Background())
	for _, m := range t.replicas {
		go os.RemoveAll(filepath.Dir(m.root)) // thousands of links, if a folder around the project is full
	}
}

// accept gives the units their results.
func (s *Session) accept(t *basis, why map[*unit]string) {
	seen := map[string]bool{}
	for _, u := range t.units {
		c := t.found[u]
		if t.errs[u] == nil {
			u.from = c.made
		}
		if was, ok := t.base[u]; ok {
			u.from = was.made // it may have a later result
		} else if t.errs[u] == nil {
			u.deps, u.last, u.made = c.deps, c, c.made
			u.remember(c)
		} else if why[u] != "" {
			u.deps = append(u.deps, c.deps...)
		}
		for _, f := range t.changed(c.deps) {
			if !t.known(f) && !slices.Contains(s.around.built, f) {
				s.around.built = append(s.around.built, f) // nobody has seen that save
			}
		}
	}
	for _, u := range s.units {
		for _, f := range u.files() {
			seen[f] = true
		}
	}
	s.recent.mu.Lock()
	defer s.recent.mu.Unlock()
	for f, text := range t.texts {
		s.recent.note(f, t.files[f], sha256.Sum256(text))
		if !seen[f] {
			s.around.files[f] = t.files[f] // no unit uses it after all, but it isn't new
		}
	}
}

// postpone has a library wait for the results.
func (s *Session) postpone(m *module, in []*member, stale []*unit, why string) {
	t := s.basis
	var more []*unit
	for _, e := range in {
		if !slices.Contains(s.units, e.of) {
			more = append(more, e.of)
		}
	}
	s.borrow(in)
	guess(in, m.im, s.settings.jobs())
	t.add(slices.DeleteFunc(stale, func(u *unit) bool { return slices.Contains(t.units, u) }))
	t.libs = append(t.libs, func(whys map[*unit]string) {
		if !slices.Contains(s.libs, m) {
			return // the program has closed it
		}
		for _, e := range in {
			if u := e.of; t.errs[u] != nil && u.mistake != nil {
				u.pending, s.mistaken = true, errors.Join(s.mistaken, t.errs[u])
			}
		}
		if !s.fit(m, in, func(u *unit) string { return cmp.Or(why, whys[u]) }) {
			s.libs = slices.DeleteFunc(s.libs, func(o *module) bool { return o == m })
			s.images[m.at.ID] = nil
		}
		for _, u := range more {
			if !s.part(u) {
				s.units = slices.DeleteFunc(s.units, func(o *unit) bool { return o == u })
				s.others = append(s.others, u.Source)
			}
		}
	})
}

// learnProgram returns what the program lacks and Read couldn't know of.
func (s *Session) learnProgram(t *basis, why map[*unit]string) (late []string) {
	m, d := s.exe, s.disk
	base := func(u *unit) compiled {
		if c, ok := t.base[u]; ok {
			return c
		}
		return u.last
	}
	misfits := make([]string, len(t.in))
	var wg sync.WaitGroup
	sem := make(chan struct{}, s.settings.jobs())
	for i, e := range t.in {
		u := e.of
		if f := base(u).file; why[u] == "" && f != nil && (e.locals != nil || m.has(e.Source, f)) {
			made := base(u).made
			if why[u] = t.outdated(m, e, made); why[u] != "" && !s.doubt.began.IsZero() && !slices.Contains(late, why[u]) && s.rebuildFor(why[u]) {
				late = append(late, why[u])
			} else if why[u] == "" {
				wg.Add(1)
				go func() {
					defer wg.Done()
					sem <- struct{}{}
					misfits[i] = s.misfits(m, e, base(u))
					<-sem
				}()
			}
			for f, v := range made {
				if text := m.newer(f); !t.known(f) && saved(map[string]version{f: v}, m.built) && !slices.Contains(late, text) {
					late = append(late, text)
				}
			}
		}
	}
	slices.Sort(late)
	wg.Wait()
	for i, e := range t.in {
		why[e.of] = cmp.Or(why[e.of], misfits[i])
		if misfits[i] != "" && (slices.ContainsFunc(slices.Collect(maps.Keys(base(e.of).made)), s.doubt.late) || s.doubt.other[e.Source] && s.rebuildFor(misfits[i])) {
			late = append(late, misfits[i])
		}
	}
	early := m.parts
	m.linked(func() {
		if m.parts = map[string]*part{}; t.real != nil {
			m.prog = t.real
		}
		s.fill(m, t.in, func(u *unit) (compiled, string) {
			if why[u] != "" {
				return compiled{}, why[u]
			}
			return base(u), ""
		})
	})
	for src, p := range early { // others refer to it
		if is := m.parts[src]; is != nil {
			*p, m.parts[src] = *is, p
		}
	}
	for _, e := range t.in {
		if d.has[e.Source] = m.parts[e.Source] != nil; why[e.of] == "" {
			d.built[e.Source] = base(e.of)
		}
	}
	return late
}

// rebuildFor reports whether another build may help. If one was run for the same
// reason before, it says instead that it didn't.
func (s *Session) rebuildFor(why string) bool {
	if s.unhelped[why] {
		if s.Warn != nil {
			s.Warn(why + ". Building again didn't help")
		}
		return false
	}
	if s.unhelped == nil {
		s.unhelped = map[string]bool{}
	}
	s.unhelped[why] = true
	return true
}

func (m *module) newer(file string) string {
	return fmt.Sprintf("%s was changed after %s was built", filepath.Base(file), m.name())
}

// outdated says why the program may not have these versions of a source and its
// headers.
func (t *basis) outdated(m *module, e *member, made map[string]version) (why string) {
	then := t.made[e.Source]
	for _, f := range slices.Sorted(maps.Keys(made)) {
		since := func(t time.Time) bool { return saved(map[string]version{f: made[f]}, t) }
		if since(m.built) {
			why = m.newer(f)
		} else if slices.Contains(t.behind[e.Source], f) || !then.IsZero() && !t.known(f) && since(then) && t.from(m, e) {
			why = fmt.Sprintf("%s was changed after %s was compiled, and the build didn't notice", filepath.Base(f), filepath.Base(e.Source))
		}
	}
	return why
}

// when returns when the build made something of the source, and whether it is a
// recorded one.
func (e *member) when() (then time.Time, recorded bool) {
	fi, err := os.Stat(e.Product)
	if recorded = err == nil; !recorded {
		fi, err = os.Stat(e.Object())
	}
	if err == nil {
		then = fi.ModTime()
	}
	return then, recorded
}

// from reports whether the program may have been linked from the object file
// that there was when it was read.
func (t *basis) from(m *module, e *member) bool {
	if now, recorded := e.when(); recorded || !now.Equal(t.made[e.Source]) {
		return true
	}
	made, known := m.im.MadeFrom(e.Object(), e.unit)
	return made || !known
}

// reuse takes the results of an earlier basis that still hold.
func (t *basis) reuse(old *basis) {
	if old == nil {
		return
	}
	for _, u := range t.units {
		if c, ok := old.found[u]; ok && old.errs[u] == nil && old.same(u, nil) && maps.Equal(c.made, versions(slices.Collect(maps.Keys(c.made)))) {
			t.found[u] = c
		}
	}
}

// guess finds out what the program has of its files, from the symbols of the
// project's own object files.
func guess(in []*member, im *image.Image, jobs int) {
	used, lost := make([]bool, len(in)), make([]bool, len(in))
	var wg sync.WaitGroup
	sem := make(chan struct{}, jobs)
	for i, e := range in {
		if used[i] = e.locals != nil; used[i] && e.of.Optimised() == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			used[i], lost[i] = im.Has(e.Made(), e.locals)
			<-sem
		}()
	}
	wg.Wait()
	for i, e := range in {
		e.of.used, e.of.lost = e.of.used || used[i], e.of.lost || lost[i]
	}
}

// late returns the files that were changed after the program was built. known
// are such files.
func (s *Session) late(b *build, in []*member, known []string) []string {
	var out []string
	add := func(u *unit, files []string) {
		files = slices.DeleteFunc(slices.Clone(files), func(f string) bool { return slices.Contains(known, f) || slices.Contains(out, f) })
		if len(files) > 0 && !u.current() {
			used := append(s.headers(u), u.Source)
			files = slices.DeleteFunc(files, func(f string) bool { return !slices.Contains(used, f) })
		}
		out = append(out, files...)
	}
	for _, e := range in {
		u := e.of
		other := b.exe.prog.Unsure[e.Source]
		if !u.used && e.locals == nil && (other == nil || other.File == nil || !b.exe.has(e.Source, other.File)) {
			continue
		}
		add(u, newer(u.files(), b.exe.built))
		then, recorded := e.when()
		if b.basis != nil {
			b.basis.made[e.Source] = then
		}
		if !then.IsZero() {
			add(u, slices.DeleteFunc(u.files(), func(f string) bool {
				return !slices.Contains(s.misplaced, f) || touched(f) <= then.UnixNano()
			}))
		}
		if recorded {
			add(u, newer(u.files(), then))
		} else if !then.IsZero() {
			files := newer(u.files(), then)
			if len(files) == 0 {
				continue
			}
			made, known := b.exe.im.MadeFrom(e.Object(), e.unit)
			if !made && known {
				continue
			}
			if b.basis == nil || made && s.exe != nil {
				add(u, files) // the caller can have the build make it again
			} else {
				b.basis.behind[e.Source] = files
			}
		}
	}
	slices.Sort(out)
	return out
}

// headers returns those that a source uses, without compiling it.
func (s *Session) headers(u *unit) []string {
	if u.Modular {
		return u.deps
	}
	f, err := os.CreateTemp(s.tmp, "d")
	if err != nil {
		return u.deps
	}
	f.Close()
	defer os.Remove(f.Name())
	args := u.List(f.Name())
	if u.PCH != "" {
		h := f.Name() + ".h"
		defer os.Remove(h)
		if err := os.WriteFile(h, []byte(s.first()+include(u.PCH)), 0o600); err != nil {
			return u.deps
		}
		args = u.WithPCH(args, h, false)
	}
	if err := s.compiler(s.ctx, &u.Entry, args); err != nil {
		return u.deps
	}
	deps, _, err := s.deps(f.Name(), &u.Entry)
	if err != nil {
		return u.deps
	}
	return deps
}
