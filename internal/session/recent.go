package session

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// A text that a file had not long ago comes back with an undo or another
// branch. Its object file is kept, to patch without a compile. It is read anew
// then, as linking may change what was read, and compared with what the program
// has now.

const (
	maxRecent     = 20 // for each source
	maxRecentSize = 200 << 20
)

type recent struct {
	mu    sync.Mutex
	all   []*result // the one used last is at the end
	texts map[string]*text
	sums  map[string]map[version][sha256.Size]byte // of all versions that were read
}

type result struct {
	u          *unit
	object     string
	size       int64
	compiled   compiled // without the contents
	root       string   // of its file
	lambdas    layout.Lambdas
	names      []obj.Made
	places     map[string]obj.Place
	inlined    map[string][]obj.Place
	source, is [sha256.Size]byte // what the source and everything together were
}

// text is what a file has in it.
type text struct {
	at    [2]version // the second one can't be set by hand
	is    [sha256.Size]byte
	names []string // of the files that it includes or looks for
	whole bool
	macro bool   // where whole is false: as compdb.ByMacro
	own   string // a macro in it that depends on where the source is, or ""
}

// view is the files at one moment.
type view struct {
	s       *Session
	texts   map[string]*text
	folders map[string]map[string]bool
	sums    map[*string][sha256.Size]byte // by list: most results have the same one
	latest  int64                         // when the last of the other headers appeared that were looked for
}

func (s *Session) view() *view {
	return &view{s: s, texts: map[string]*text{}, folders: map[string]map[string]bool{}, sums: map[*string][sha256.Size]byte{}}
}

func (v *view) text(path string) *text {
	if t := v.texts[path]; t != nil {
		return t
	}
	r := &v.s.recent
	var at [2]version
	if fi, err := os.Stat(path); err == nil {
		at = [2]version{{fi.Size(), fi.ModTime().UnixNano()}, inode(fi.Sys().(*syscall.Stat_t))}
	}
	r.mu.Lock()
	t := r.texts[path]
	r.mu.Unlock()
	if t == nil || t.at != at {
		b, _ := os.ReadFile(path)
		t = &text{at: at, is: sha256.Sum256(b)}
		t.names, t.whole = compdb.Named(b)
		t.macro = !t.whole && compdb.ByMacro(b)
		for _, m := range []string{"__BASE_FILE__", "__TIMESTAMP__", "__has_embed"} {
			if bytes.Contains(b, []byte(m)) {
				t.own = m
			}
		}
		texts.note(path, at[0], at[1].changed, t.is)
		if time.Since(time.Unix(0, at[1].changed)) > 50*time.Millisecond { // or it may change again at the same time
			r.mu.Lock()
			if r.texts == nil {
				r.texts = map[string]*text{}
			}
			r.texts[path] = t
			r.note(path, at[0], t.is)
			r.mu.Unlock()
		}
	}
	v.texts[path] = t
	return t
}

func (v *view) has(path string) bool {
	dir, name := filepath.Split(path)
	in, ok := v.folders[dir]
	if !ok {
		in = map[string]bool{}
		if d, err := os.Open(dir); err == nil {
			names, _ := d.Readdirnames(-1)
			d.Close()
			for _, n := range names {
				in[n] = true
			}
		}
		v.folders[dir] = in
	}
	return in[name]
}

// of tells two compiles of a unit apart that may have different results: by
// the contents of all files, the command, the compiler, and which of the places where a
// header could be found have one. It reports false if there may be more to it.
func (v *view) of(u *unit, deps, all []string) (sum [sha256.Size]byte, ok bool) {
	if sum, ok = v.sums[&all[0]]; ok {
		return sum, true
	}
	h := sha256.New()
	fmt.Fprintf(h, "%q\n", u.Command("", ""))
	for _, c := range u.Compiler() {
		if strings.Contains(c, "/") && !filepath.IsAbs(c) {
			c = filepath.Join(u.Dir, c)
		}
		if p, err := exec.LookPath(c); err == nil {
			fmt.Fprintln(h, p, versions([]string{p})[p])
		}
	}
	own := map[string]bool{u.Source: true}
	for _, d := range deps {
		own[d] = true
	}
	v.places(h, &u.Entry, own, all)
	for _, f := range all {
		t := v.text(f)
		fmt.Fprintf(h, "%s %x\n", f, t.is)
		if own[f] && !t.whole && !t.macro {
			return sum, false
		}
	}
	h.Sum(sum[:0])
	v.sums[&all[0]] = sum
	return sum, true
}

// found tells apart which of the places have a file where the headers could be
// that these files include. It reports false if one of them got its file later,
// which a compile that began then may not have seen.
func (s *Session) found(e *compdb.Entry, files []string, began time.Time) (sum [sha256.Size]byte, ok bool) {
	v, own, h := s.view(), map[string]bool{}, sha256.New()
	for _, f := range files {
		own[f] = true
	}
	v.places(h, e, own, files)
	h.Sum(sum[:0])
	return sum, v.latest <= began.Add(-coarse).UnixNano()
}

func (v *view) places(h io.Writer, e *compdb.Entry, own map[string]bool, all []string) {
	seen, used := map[string]bool{}, map[string]bool{}
	for _, f := range all {
		used[f] = true
	}
	look := func(path string) {
		if !seen[path] {
			seen[path] = true
			if v.has(path) {
				fmt.Fprintln(h, "has", path)
				if !used[path] {
					v.latest = max(v.latest, touched(path))
				}
			}
		}
	}
	folders, forced := e.Search()
	find := func(name string) {
		if !seen[name] {
			seen[name] = true
			for _, d := range folders {
				look(filepath.Join(d, name[1:]))
			}
		}
	}
	for _, n := range forced {
		look(filepath.Join(e.Dir, n[1:]))
		find(n)
	}
	for _, f := range all {
		if own[f] && v.text(f).macro {
			v.guess(append([]string{filepath.Dir(f)}, folders...), all, look)
		}
		for _, n := range v.text(f).names {
			if own[f] && n[0] == '"' {
				look(filepath.Join(filepath.Dir(f), n[1:]))
			}
			find(n)
		}
	}
}

// guess looks wherever a header that a macro names could be found instead: it is one of
// those that were read, by its path from one of the folders.
func (v *view) guess(folders, all []string, look func(path string)) {
	seen := map[string]bool{}
	for _, f := range all {
		for _, d := range folders {
			if n, err := filepath.Rel(d, f); err == nil && !seen[n] {
				seen[n] = true
				for _, d := range folders {
					look(filepath.Join(d, n))
				}
			}
		}
	}
}

// astray says why a compile in another folder may read these files in another
// way than the normal one, or "".
func (s *Session) astray(e *compdb.Entry, files []string) string {
	v, dir, folders := s.view(), filepath.Dir(e.Source), e.HeaderFolders()
	for _, f := range files {
		t := v.text(f)
		if t.own != "" {
			return fmt.Sprintf("%s has %s", filepath.Base(f), t.own)
		}
		for _, n := range t.names {
			near, here := filepath.Join(filepath.Dir(f), n[1:]), filepath.Join(dir, n[1:])
			if n[0] != '"' || filepath.IsAbs(n[1:]) || near == here || near != f && v.has(near) || !v.has(here) {
				continue
			}
			i := slices.IndexFunc(folders, func(d string) bool { return v.has(filepath.Join(d, n[1:])) })
			if i < 0 || !sameFile(filepath.Join(folders[i], n[1:]), here) {
				return fmt.Sprintf("with precompiled headers, %s could include another %s", filepath.Base(f), n[1:])
			}
		}
	}
	return ""
}

// vague is astray for headers that the source includes later. Nothing has
// compared what they include, so it has to be plain.
func (s *Session) vague(u *unit, f *fast, headers []string) string {
	v := s.view()
	for _, h := range headers {
		if h != u.Source && filepath.Dir(h) != filepath.Dir(u.Source) && !slices.Contains(f.deps, h) && !v.text(h).whole {
			return fmt.Sprintf("a macro names a header in %s", filepath.Base(h))
		}
	}
	return ""
}

func sameFile(a, b string) bool {
	is, err := os.Stat(a)
	other, oerr := os.Stat(b)
	return err == nil && oerr == nil && os.SameFile(is, other)
}

// recall returns the result of an earlier compile of the same. The object file
// gets the name keep, if that isn't "".
func (s *Session) recall(u *unit, keep string) (compiled, bool) {
	r := &s.recent
	r.mu.Lock()
	var mine []*result
	for _, a := range slices.Backward(r.all) {
		if a.u == u.real() {
			mine = append(mine, a)
		}
	}
	r.mu.Unlock()
	v := s.view()
	for _, a := range mine {
		if v.text(u.Source).is != a.source {
			continue
		}
		if is, ok := v.of(u, a.compiled.deps, a.compiled.all); !ok || is != a.is {
			continue
		}
		c, err := a.open(u)
		if err != nil {
			s.lose(func(b *result) bool { return b == a })
			return c, false
		}
		if offer(a.object, keep) {
			c.file.Path = keep
		} else {
			c.file.Sections = nil
		}
		if keep != "" {
			c.debug = keepFile(a.object, s.tmp)
		}
		c.again = true
		r.mu.Lock()
		if i := slices.Index(r.all, a); i >= 0 {
			r.all = append(slices.Delete(r.all, i, i+1), a)
		}
		r.mu.Unlock()
		return c, true
	}
	return compiled{}, false
}

func (a *result) open(u *unit) (c compiled, err error) {
	c = a.compiled
	if c.file, err = u.open(a.object); err != nil {
		return c, err
	}
	c.file.Root, c.file.Lambdas, c.file.Places, c.file.Inlined, c.file.Made = a.root, a.lambdas, a.places, a.inlined, a.names
	c.file.Copy, c.file.Declared = [2]string{c.copy, u.Name()}, c.declared
	if c.by != nil {
		c.file.Equate(c.by.pairs)
	}
	return c, nil
}

// store keeps a result that is up to date, or one that is of the build. began is
// when its compile did, or when the files were read that it's from. The first
// ones come in the order in which they are likely to be needed, so there the
// later ones go first.
func (s *Session) store(u *unit, c compiled, object []byte, began time.Time, first bool) {
	if len(c.all) == 0 || !u.Plain() {
		return
	}
	v := s.view()
	u = u.real()
	a := &result{u: u, size: int64(len(object)), compiled: c, root: c.file.Root, lambdas: c.file.Lambdas, places: c.file.Places, inlined: c.file.Inlined, names: c.file.Made, source: v.text(u.Source).is}
	a.compiled.file, a.compiled.debug, a.compiled.object, a.compiled.whole = nil, nil, nil, ""
	is, ok := v.of(u, c.deps, c.all)
	if !ok || v.latest > began.Add(-coarse).UnixNano() || !maps.Equal(c.made, versions(slices.Collect(maps.Keys(c.made)))) {
		if !first {
			return
		}
		a.source = [sha256.Size]byte{} // only for a Twin
	} else if a.is = is; first {
		s.toShelf(u, c, object, is)
	}
	r := &s.recent
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.all {
		if b.u == u && slices.Equal(b.compiled.all, c.all) && slices.Equal(b.compiled.deps, c.deps) {
			a.compiled.all, a.compiled.deps = b.compiled.all, b.compiled.deps
		}
	}
	f, err := os.CreateTemp(s.tmp, "r*.o")
	if err != nil {
		return
	}
	a.object = f.Name()
	if _, err := f.Write(object); errors.Join(err, f.Close()) != nil {
		os.Remove(a.object)
		return
	}
	if first {
		r.all = slices.Insert(r.all, 0, a)
	} else {
		r.all = append(r.all, a)
	}
	mine, size := 0, int64(0)
	for i := len(r.all) - 1; i >= 0; i-- {
		b := r.all[i]
		if b.u == u {
			mine++
		}
		if size += b.size; size > maxRecentSize || b.u == u && mine > maxRecent {
			size -= b.size
			r.all = slices.Delete(r.all, i, i+1)
			os.Remove(b.object)
		}
	}
}

func (s *Session) lose(which func(*result) bool) {
	r := &s.recent
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = slices.DeleteFunc(r.all, func(a *result) bool {
		if which(a) {
			os.Remove(a.object)
			return true
		}
		return false
	})
}
