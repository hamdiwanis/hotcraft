package record

import (
	"bytes"
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

type way struct {
	compile
	made   string
	how    *product
	intact bool // no other build made it again
}

// sources are what the program says it was made from, some without their folder.
// run runs a command in a folder, jobs of them at once.
func Load(path, exe string, sources []string, jobs int, files compdb.Files, run func(dir string, args []string) error) (entries []compdb.Entry, missing []string, err error) {
	all, err := read(path)
	if err != nil {
		return nil, nil, err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return nil, nil, err
	}
	exe = real(exe)
	program, libraries := all.parts(exe)
	own, shared := all.ways(program, exe), all.ways(libraries, exe)

	inside, names := map[string]bool{}, map[string]bool{}
	for _, s := range sources {
		if filepath.IsAbs(s) && exists(s) {
			inside[real(s)] = true
		} else {
			names[filepath.Base(s)] = true
		}
	}

	good, doubtful, lost := map[string]*way{}, map[string]*way{}, map[string]bool{}
	sort := func(s string, w []*way) {
		switch {
		case len(w) == 1 && w[0].intact:
			good[s] = w[0]
		case len(w) == 1 && !w[0].how.Linked:
			doubtful[s] = w[0]
		default:
			lost[s] = true
		}
	}
	for s, w := range own {
		// An archive can have files that the program doesn't use. On macOS the
		// program doesn't mention an object file of which nothing is left.
		direct := runtime.GOOS == "darwin" && slices.ContainsFunc(w, func(w *way) bool { return w.made == exe || slices.Contains(all[exe].In, w.made) })
		if inside[s] || names[filepath.Base(s)] || len(sources) == 0 || direct {
			sort(s, w)
		}
	}
	for s, w := range shared {
		if own[s] == nil && !inside[s] {
			sort(s, w)
		}
	}
	same := again(doubtful, jobs, run)
	for s, w := range doubtful {
		if same[s] {
			good[s] = w
		} else {
			lost[s] = true
		}
	}
	if len(same) > 0 {
		if err := change(path, func(all made) {
			for s := range same {
				if p := all[good[s].made]; p != nil {
					p.stamp(good[s].made)
				}
			}
		}); err != nil {
			return nil, nil, err
		}
	}

	folders, have := map[string]bool{}, map[string]bool{}
	for s := range good {
		folders[filepath.Dir(s)] = true
		have[filepath.Base(s)] = true
	}
	for s := range inside {
		if isSource(s) && good[s] == nil {
			lost[s] = true
		}
	}
	for n := range names {
		for f := range folders {
			if p := filepath.Join(f, n); isSource(p) && !have[n] && exists(p) {
				lost[p] = true
			}
		}
	}
	for _, w := range good {
		e := compdb.Entry{Dir: w.Dir, Source: w.Source, Args: w.Args, Product: w.made}
		if !w.how.Linked {
			e.Args[len(e.Args)-1] = w.made
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b compdb.Entry) int { return cmp.Compare(a.Source, b.Source) })
	headers := compdb.Headers{}
	for path, p := range all {
		if p.Header != "" {
			headers[path] = p.Header
		}
	}
	for i := range entries {
		entries[i].Freeze(files, good[entries[i].Source].Files)
	}
	compdb.Resolve(entries, headers)
	return entries, slices.Sorted(maps.Keys(lost)), nil
}

// The program may load any shared library of the build later.
func (m made) parts(exe string) (own, shared map[string]bool) {
	own, shared = map[string]bool{}, map[string]bool{}
	var walk func(path string, into map[string]bool)
	walk = func(path string, into map[string]bool) {
		p := m[path]
		if p == nil || into[path] {
			return
		}
		into[path] = true
		for _, in := range p.In {
			if i := m[in]; i != nil && !i.Shared {
				walk(in, into)
			}
		}
	}
	walk(exe, own)
	for path, p := range m {
		if p.Shared {
			walk(path, shared)
		}
	}
	return own, shared
}

// Libraries returns the shared libraries that the build made.
func Libraries(path string) (out []string) {
	all, _ := read(path)
	for file, p := range all {
		if p.Shared && exists(file) {
			out = append(out, file)
		}
	}
	slices.Sort(out)
	return out
}

func (m made) ways(of map[string]bool, exe string) map[string][]*way {
	whole := m[exe] != nil && m[exe].unchanged(exe)
	out, own := map[string][]*way{}, os.Environ()
	for path := range of {
		p := m[path]
		for _, c := range p.Compiles {
			if s := real(c.Source); exists(s) {
				c.Args = c.within(own)
				out[s] = append(out[s], &way{c, path, p, p.unchanged(path) || whole && !exists(path)})
			}
		}
	}
	return out
}

// A command that still makes the same object file as another build holds.
func again(ways map[string]*way, jobs int, run func(dir string, args []string) error) map[string]bool {
	same := map[string]bool{}
	dir, err := private.Temporary()
	if err != nil {
		return same
	}
	defer private.Remove(dir)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, jobs)
	n := 0
	for s, w := range ways {
		n++
		out := filepath.Join(dir, strconv.Itoa(n)+".o")
		args := append(slices.Clone(w.Args[:len(w.Args)-1]), out)
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if run(w.Dir, args) != nil {
				return
			}
			a, errA := os.ReadFile(w.made)
			b, errB := os.ReadFile(out)
			mu.Lock()
			defer mu.Unlock()
			if errA == nil && errB == nil && bytes.Equal(a, b) {
				same[s] = true
			}
		}()
	}
	wg.Wait()
	return same
}

func Compiled(path, source string) bool {
	all, err := read(path)
	fi, ferr := os.Stat(source)
	if err != nil || ferr != nil {
		return false
	}
	for file, p := range all {
		if p.Changed >= fi.ModTime().UnixNano() && p.unchanged(file) && p.makes(source) {
			return true
		}
	}
	return false
}

func (p *product) makes(source string) bool {
	return slices.ContainsFunc(p.Compiles, func(c compile) bool { return real(c.Source) == source })
}

// Discard has the next build compile some sources again.
func (r *Recorder) Discard(sources []string) {
	all, err := read(r.Path)
	if err != nil {
		return
	}
	for path, p := range all {
		if slices.ContainsFunc(sources, p.makes) {
			os.Remove(path)
		}
	}
}
