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
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/unity"
)

// A unity file includes other sources. To compile one of them, a compiler has to
// read all before it, but not the bodies of the functions there. So a save
// compiles only a part: the unity file without the bodies in the other sources.
// What differs from the part before the save goes into the result of the last
// compile of all.

// united is what the parts of a unity file have in common.
type united struct {
	file  *unity.File
	names []string // of the sources
	view  *unity.View
	clang bool
	dir   string
	base  compiled // of all
	sums  map[string][sha256.Size]byte
	found [sha256.Size]byte
	parts map[string]*half // by source
	used  time.Time

	mu sync.Mutex // while one is compiled
}

// half is the part for one source.
type half struct {
	source string
	text   string // as it was for base
	was    *unity.Source
	plain  []bool // the functions that an edit may be in
	start  string // what comes before the source
	end    string // and after it
	header string // start and the headers that the source begins with, precompiled, or ""
	size   int64

	before, after compiled
	now           string // the text for after
	why           string // it didn't work
}

const maxParts = 4 // that are kept ready of a unity file

// parts returns the sources that a unity file includes, or nil if it's none.
func (u *unit) parts() (*unity.File, []string) {
	b, err := os.ReadFile(u.Source)
	if err != nil || !compdb.Unity(b) {
		return nil, nil
	}
	f, ok := unity.Read(string(b))
	if !ok {
		return nil, nil
	}
	var names []string
	for _, in := range f.Includes {
		name := in.Path
		if !filepath.IsAbs(name) {
			name = filepath.Join(filepath.Dir(u.Source), name)
		}
		if name = filepath.Clean(name); missing(name) || slices.Contains(names, name) {
			return nil, nil
		}
		names = append(names, name)
	}
	return f, names
}

// unites reports whether the unit is a unity file with one of these sources.
func (u *unit) unites(files map[string]bool) bool {
	_, names := u.parts()
	return slices.ContainsFunc(names, func(n string) bool { return files[n] })
}

// latest sorts sources by when they changed, the last one first.
func latest(names []string) []string {
	when := versions(names)
	out := slices.Clone(names)
	slices.SortStableFunc(out, func(a, b string) int { return int(min(max(when[b].changed-when[a].changed, -1), 1)) })
	return out
}

func (q *faster) parts(u *unit) *united {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.united[u.key]
}

// edits returns the sources with other bodies than in the last compile of all.
func (g *united) edits(s *Session, u *unit) (texts map[string]string, why string) {
	v := s.view()
	texts = map[string]string{}
	for f, sum := range g.sums {
		if v.text(f).is == sum {
			continue
		}
		h := g.parts[f]
		if h == nil && slices.Contains(g.names, f) {
			return nil, "nothing was prepared for " + filepath.Base(f)
		} else if h == nil {
			return nil, filepath.Base(f) + " changed"
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, filepath.Base(f) + " can't be read"
		}
		is, ok := unity.Scan(string(b))
		if !ok {
			return nil, filepath.Base(f) + " can't be read"
		}
		if why := cmp.Or(h.why, g.view.Only(h.was, is, h.plain)); why != "" {
			return nil, why
		}
		texts[f] = string(b)
	}
	if found, _ := s.found(&u.Entry, append([]string{u.Source}, g.base.all...), time.Now()); found != g.found {
		return nil, "it may find other headers now"
	}
	return texts, ""
}

// compilePart compiles only what the saved sources of a unity file need. ok is
// false if that isn't possible, or not sure to give what a compile of all does.
func (s *Session) compilePart(ctx context.Context, u *unit, keep string) (c compiled, ok bool, err error) {
	g := s.quick().parts(u)
	if g == nil || u.in != nil {
		return c, false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	texts, why := g.edits(s, u)
	if why != "" || len(texts) == 0 {
		c.whole = why
		return c, false, nil
	}
	s.show(ctx, u)
	c = g.base
	c.types, c.part = maps.Clone(c.types), []string{}
	kept := &keptFile{whole: g.base.debug, parts: map[string]*keptFile{}}
	edited := slices.Sorted(maps.Keys(texts))
	known := func(f string) int { // the latest one last: debuggers read about that
		if g.parts[f].now == texts[f] {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(edited, func(a, b string) int { return known(a) - known(b) })
	for _, f := range edited {
		h := g.parts[f]
		if h.after.file == nil || h.now != texts[f] {
			after, err := s.compileHalf(ctx, u, g, h, texts[f], keep)
			if ctx.Err() != nil || hung(err) {
				return after, true, err
			} else if err != nil { // most likely a mistake in the source
				return compiled{whole: "it doesn't compile"}, false, nil
			}
			h.after, h.now, c.part = after, texts[f], append(c.part, f)
			if !slices.Equal(h.before.all, after.all) {
				h.why = filepath.Base(f) + " includes other headers now"
			}
		}
		if h.why == "" {
			h.why = s.graft(&c, h, kept)
		}
		if h.why != "" {
			return compiled{whole: h.why}, false, nil
		}
	}
	c.deps, c.all, c.debug, c.object = slices.Clone(c.deps), slices.Clone(c.all), kept, nil
	c.declared = s.declared(u, c.deps)
	c.file.Declared = c.declared
	g.used = time.Now()
	if err := s.sameMacros(ctx, &u.Entry, c.deps); err != nil {
		return c, true, err
	}
	return c, true, nil
}

// graft puts what an edit changed in a part into the result of all.
func (s *Session) graft(c *compiled, h *half, kept *keptFile) (why string) {
	part := obj.Part{Was: h.before.file, Is: h.after.file, Mark: unity.Mark, Source: h.source}
	now, names, why := c.file.Graft(part)
	if why != "" {
		return why
	}
	if why = link.Relies(c.file, now, names, part.Has); why != "" {
		return why
	}
	if why = follow(c.types, h.before.types, h.after.types); why != "" {
		return why
	}
	for _, n := range names {
		kept.parts[n] = h.after.debug
	}
	c.file = now
	return ""
}

// follow has types change as they did from one compile of a part to the other.
func follow(types, was, is layout.Types) (why string) {
	for n, l := range is {
		old, had := was[n]
		if had && old == l {
			continue
		}
		all, ok := types[n]
		if had && !agree(n, old, l) || ok && !agree(n, all, l) {
			return "the layout of " + n + " changed"
		}
		if !ok || len(l) > len(all) {
			types[n] = l
		}
	}
	return ""
}

// agree reports whether two compiles say the same of a type. One may only know
// the name of a class that an alias stands for.
func agree(name, a, b string) bool {
	return a == b || strings.HasPrefix(name, "alias ") && len(layout.Changed(layout.Types{name: a}, layout.Types{name: b})) == 0
}

// unite prepares the part for the source of a unity file that changed last. The results
// are as for precompile.
func (s *Session) unite(u *unit, file *unity.File, names []string) (done bool, why string, err error) {
	q := s.quick()
	sources := latest(names)
	old := q.parts(u)
	if old != nil {
		old.mu.Lock()
		_, why := old.edits(s, u)
		ready := why == "" && old.parts[sources[0]] != nil
		old.mu.Unlock()
		if ready {
			return false, "", nil
		}
	}
	began := time.Now()
	g := &united{file: file, names: names, sums: map[string][sha256.Size]byte{}, parts: map[string]*half{}, used: began}
	texts, scanned := map[string]string{}, map[string]*unity.Source{}
	outline := ""
	for _, f := range names {
		b, err := os.ReadFile(f)
		if err != nil {
			return false, filepath.Base(f) + " can't be read", nil
		}
		texts[f] = string(b)
		if scanned[f], _ = unity.Scan(texts[f]); f == sources[0] && scanned[f] != nil {
			outline = unity.Outline(scanned[f], f, func(i int) bool { return scanned[f].Functions[i].Plain })
		}
	}
	about := outline + sources[0]
	q.mu.Lock()
	r, ok := q.refused[u.key]
	q.mu.Unlock()
	if ok && r.preamble == about && r.stamp == stamp(r.headers) {
		return false, "", nil
	}
	dir := ""
	refuse := func(format string, args ...any) (bool, string, error) {
		if dir != "" && missing(dir) {
			return false, "somebody deleted hcc's temporary files", nil
		}
		h := slices.DeleteFunc(append(slices.Clone(g.base.all), u.Source), func(f string) bool { return slices.Contains(names, f) })
		q.mu.Lock()
		q.refused[u.key] = refusal{about, h, stamp(h)}
		q.mu.Unlock()
		return false, "", fmt.Errorf(format, args...)
	}
	if why := undivided(&u.Entry); why != "" {
		return refuse("%s", why)
	}
	for f, is := range scanned {
		if is == nil {
			return refuse("%s has something that hcc can't read", filepath.Base(f))
		} else if n := is.Unusual(); n != "" {
			return refuse("%s has %s", filepath.Base(f), n)
		}
	}
	if g.clang, err = s.isClang(q.ctx, &u.Entry); err != nil {
		return refuse("%v", err)
	}
	if dir, err = folder(s.tmp, "u"); err != nil {
		return false, "", err
	}
	g.dir = dir
	defer func() {
		if !done {
			os.RemoveAll(dir)
		}
	}()

	var perr error
	var expanded []byte
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		out := filepath.Join(dir, "a.i")
		args := append(u.Preprocess(out), "-dD")
		if u.PCH != "" {
			args = u.WithPCH(args, u.PCH, false)
		}
		if perr = s.compiler(q.ctx, &u.Entry, args); perr == nil {
			expanded, perr = os.ReadFile(out)
			os.Remove(out)
		}
	}()
	object := filepath.Join(dir, "a.o")
	base, known := s.recall(u, object)
	if !known {
		base, err = s.compileWith(q.ctx, u, nil, "", object)
	}
	wg.Wait()
	if err != nil || perr != nil {
		return false, "it doesn't compile now", nil
	}
	base.object, base.again = nil, false
	g.base = base
	all := append([]string{u.Source}, base.all...)
	for _, f := range all {
		if max(at(f).changed, touched(f)) > began.Add(-settled).UnixNano() {
			return false, changedMeanwhile, nil
		}
	}
	v := s.view()
	for _, f := range all {
		t := v.text(f)
		if g.sums[f] = t.is; !t.whole && slices.Contains(base.deps, f) {
			return refuse("a macro names a header in %s", filepath.Base(f))
		}
	}
	for f, text := range texts {
		if g.sums[f] != sha256.Sum256([]byte(text)) {
			return false, changedMeanwhile, nil
		}
	}
	if g.found, ok = s.found(&u.Entry, all, began); !ok {
		return false, changedMeanwhile, nil
	}
	if why := s.astray(&u.Entry, all); why != "" {
		return refuse("%s", why)
	}

	g.view = unity.Look(string(expanded), u.Dir, names)
	expanded = nil
	plain, others := map[string][]bool{}, make([]string, len(names))
	for i, f := range names {
		is := scanned[f]
		if n := g.view.Counts(is); n != "" {
			return refuse("%s uses %s", filepath.Base(f), n)
		} else if g.view.Names[f] == "" {
			return refuse("the compiler reads another %s", filepath.Base(f))
		}
		plain[f] = g.view.Plain(is, f)
		is, ok := unity.Absolute(is, filepath.Dir(f)+"/", func(path string) bool { return !missing(path) })
		if !ok {
			return refuse("a macro names a header in %s", filepath.Base(f))
		}
		others[i] = filepath.Join(dir, fmt.Sprintf("%d-%s", i, filepath.Base(f)))
		if err := os.WriteFile(others[i], []byte(unity.Outline(is, g.view.Names[f], func(n int) bool { return plain[f][n] })), 0o600); err != nil {
			return false, "", err
		}
	}
	for i, f := range sources {
		if i > 0 && (old == nil || old.parts[f] == nil || len(g.parts) == maxParts) {
			continue
		}
		n := slices.Index(names, f)
		h := &half{source: f, text: texts[f], was: scanned[f], plain: plain[f], start: file.Start(u.Name(), n, others), end: file.End(u.Name(), n, others)}
		if err := s.precompileHalf(u, g, h); err != nil {
			return refuse("%v", err)
		}
		if h.before, err = s.compileHalf(q.ctx, u, g, h, h.text, ""); err != nil {
			return refuse("%s doesn't compile by itself: %s", filepath.Base(f), first(err))
		}
		if why := g.check(h); why != "" && i == 0 {
			return refuse("%s", why)
		} else if why == "" {
			g.parts[f] = h
		}
	}
	for _, f := range all {
		if v := s.view(); v.text(f).is != g.sums[f] {
			return false, changedMeanwhile, nil
		}
	}
	s.keepParts(u, g)
	return true, "", nil
}

// undivided says why a unity file is always compiled as a whole, or "".
func undivided(e *compdb.Entry) string {
	switch {
	case e.Optimised() != "" || e.Exact || e.Unsplit:
		return "the compiler optimises it as a whole"
	case e.Modular:
		return "it uses modules"
	case !e.Plain():
		return "its command has more than options"
	}
	for _, a := range e.Args {
		for _, no := range []string{"-fsanitize", "--coverage", "-ftest-coverage", "-fnon-call-exceptions", "-fasync-exceptions", "-finstrument", "-frandom-seed", "-save-temps"} {
			if strings.HasPrefix(a, no) {
				return "its command has " + a
			}
		}
	}
	return ""
}

// precompileHalf precompiles what comes before a source. Without that, it's read each time.
func (s *Session) precompileHalf(u *unit, g *united, h *half) error {
	if !u.Precompilable() || g.clang && strings.Contains(g.dir, "=") {
		return nil
	}
	ctx := s.quick().ctx
	dir, err := os.MkdirTemp(g.dir, "p")
	if err != nil {
		return err
	}
	is, ok := unity.Absolute(h.was, filepath.Dir(h.source)+"/", func(path string) bool { return !missing(path) })
	if !ok {
		return errors.New("it can't be read")
	}
	headers, _ := unity.Split(is, g.view.Names[h.source])
	header, deps, expanded := filepath.Join(dir, u.HeaderName()), filepath.Join(dir, "p.d"), filepath.Join(dir, "p.i")
	if err := os.WriteFile(header, []byte(s.first()+h.start+headers), 0o600); err != nil {
		return err
	}
	var eerr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		eerr = s.compiler(ctx, &u.Entry, u.Expand(header, expanded, g.clang))
	}()
	args, out := u.Precompile(header, deps, g.clang)
	err = s.compiler(ctx, &u.Entry, args)
	wg.Wait()
	text, rerr := os.ReadFile(expanded)
	os.Remove(expanded)
	if errors.Join(err, eerr, rerr) != nil || compdb.Open(text) != "" {
		os.RemoveAll(dir)
		return ctx.Err()
	}
	if fi, err := os.Stat(out); err == nil {
		h.size = fi.Size()
	}
	h.header = header
	return nil
}

// check finds out which functions of a source are the same in its part as in a compile of
// all. An edit of another one needs all.
func (g *united) check(h *half) string {
	for n, l := range h.before.types {
		if is, ok := g.base.types[n]; ok && !agree(n, is, l) && !strings.HasPrefix(n, "kind of ") && !strings.ContainsAny(is+l, "\n\t") {
			return "the layout of " + n + " differs in " + filepath.Base(h.source) + " by itself"
		}
	}
	part := obj.Part{Was: h.before.file, Mark: unity.Mark}
	for n, p := range g.base.file.Places {
		if filepath.Clean(p.File) != h.source || part.Has(n) && g.base.file.Alike(n, h.before.file) {
			continue
		}
		for i, f := range h.was.Functions {
			if p.Line >= f.First && p.Line <= f.Close {
				h.plain[i] = false
			}
		}
	}
	if !slices.Contains(h.plain, true) {
		return "no function of " + filepath.Base(h.source) + " is the same without the other files"
	}
	return ""
}

// keepParts makes room for the parts of a unity file and offers them to the next save.
func (s *Session) keepParts(u *unit, g *united) {
	q := s.quick()
	q.mu.Lock()
	defer q.mu.Unlock()
	if old := q.united[u.key]; old != nil {
		os.RemoveAll(old.dir)
	}
	q.united[u.key] = g
	for {
		total, oldest := int64(0), ""
		for k, g := range q.united {
			for _, h := range g.parts {
				total += h.size
			}
			if k != u.key && (oldest == "" || g.used.Before(q.united[oldest].used)) {
				oldest = k
			}
		}
		if total <= maxFast || oldest == "" {
			return
		}
		os.RemoveAll(q.united[oldest].dir)
		delete(q.united, oldest)
	}
}

func (s *Session) compileHalf(ctx context.Context, u *unit, g *united, h *half, text, keep string) (c compiled, err error) {
	is, ok := unity.Scan(text)
	if ok {
		is, ok = unity.Absolute(is, filepath.Dir(h.source)+"/", func(path string) bool { return !missing(path) })
	}
	if !ok {
		return c, errors.New("it can't be read")
	}
	headers, rest := unity.Split(is, g.view.Names[h.source])
	if h.header == "" {
		rest = h.start + headers + rest
	}
	dir, err := s.within("o", func(dir string) error {
		src, o, deps := filepath.Join(dir, filepath.Base(u.Source)), filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d")
		if err := os.WriteFile(src, []byte(rest+h.end), 0o600); err != nil {
			return err
		}
		c = compiled{copy: src}
		args := u.CommandWith(h.header, src, o, deps, g.clang)
		if h.header == "" {
			var p *pch
			if args, p, err = s.withHeader(ctx, u, u.CommandFrom(src, o, deps, g.clang)); err != nil {
				return err
			}
			defer s.shared().release(p)
		}
		if err := s.compiler(ctx, &u.Entry, u.AllTypes(args, g.clang, s.hidesCxx(u))); errors.Is(err, errSlow) {
			return s.tooSlow(u.Source, u.Dir)
		} else if err != nil {
			return err
		}
		if c.deps, c.all, err = s.deps(deps, &u.Entry); err != nil {
			return err
		}
		if c, err = s.read(c, o, u, nil, keep); err != nil {
			return err
		}
		c.object = nil
		if c.debug == nil {
			c.debug = keepFile(o, s.tmp)
		}
		c.file.Later = c.debug.read
		return nil
	})
	os.RemoveAll(dir)
	return c, err
}
