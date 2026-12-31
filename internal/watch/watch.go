// Package watch says when files change. The system names those that do, so
// there is no need to look at all of them again and again.
package watch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	often  = 20 * time.Millisecond  // how often files without events are looked at
	calm   = 100 * time.Millisecond // how often News is asked if all have events
	seldom = 2 * time.Second        // how often all are looked at, in case an event is missing
	grace  = 2 * time.Second        // how much later than the change its event may come
)

// Gone is the stamp of a file that doesn't exist.
const Gone = "gone"

// Files are the watched files.
type Files struct {
	// Soon tells when to ask for News before Pace is over.
	Soon chan struct{}

	mu   sync.Mutex
	say  func(string)
	said map[string]bool

	src     *source // nil if the system gives no events at all
	files   map[string]*file
	ways    map[string]way
	folders map[int]*folder
	paths   map[string]*folder
	own     map[int][]*file // by the watch of the file itself

	news    int
	again   bool // a path may lead elsewhere now, or events were lost
	next    time.Time
	limit   error
	doubted []*file         // without reliable events
	silent  map[uint64]bool // file systems that gave no event for a change
	late    []*file         // changed without an event, unless it still comes
	lateAt  time.Time
	look    time.Time // when to look at the doubted files
	net     time.Time // and at the others
	looks   int       // for the tests
}

type file struct {
	path    string
	real    string // without symbolic links; empty if a folder is missing
	doubted bool
	heard   bool
	id      int // of its own watch
	inode   uint64

	exists        bool
	size, changed int64
	stamp         string
}

// folder is one that events come from.
type folder struct {
	path   string
	inside bool // also about writes in it
	far    bool
	files  map[string][]*file
	steps  map[string]string // folders and links on the way to a file, see leads
}

// way is where the path of a folder leads.
type way struct {
	real    string // without symbolic links; empty if there is no such folder
	doubted bool
}

// event is what the system says about a watch.
type event struct {
	id   int
	name string // in the folder
	any  bool   // something in the folder changed, but the name isn't known
	gone bool   // the watched thing was moved or deleted
}

// New starts without files. say is told, once each, what makes watching slower.
func New(say func(string)) *Files {
	w := &Files{Soon: make(chan struct{}, 1), say: say, said: map[string]bool{}, files: map[string]*file{}, silent: map[uint64]bool{}, news: 1}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reset()
	return w
}

// Stamps returns the size and time of files as they are now, or Gone. It watches
// them from now on.
func (w *Files) Stamps(paths []string) map[string]string { return w.stamps(paths, false) }

// Fresh is like Stamps, but looks at each file. The system tells of a change only
// after it is made, so Stamps may not know what a compiler has just read.
func (w *Files) Fresh(paths []string) map[string]string { return w.stamps(paths, true) }

func (w *Files) stamps(paths []string, fresh bool) map[string]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hear(true)
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		f := w.files[p]
		if f == nil {
			f = &file{path: p, stamp: Gone}
			w.files[p] = f
			w.place(f)
			w.update(f, true)
		} else if fresh || f.doubted || len(w.late) > 0 {
			w.update(f, false)
		}
		out[p] = f.stamp
	}
	w.report()
	return out
}

// News returns a new number, never 0, when files have changed.
func (w *Files) News() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hear(false)
	if now := time.Now(); now.After(w.look) {
		for _, f := range w.doubted {
			w.update(f, false)
		}
		w.look = after(now, 5, often, seldom)
	}
	if now := time.Now(); now.After(w.net) {
		for _, f := range w.files {
			if f.doubted {
				continue
			}
			if f.heard = false; w.update(f, false) && !f.heard {
				w.late, w.lateAt = append(w.late, f), now
			}
		}
		w.net = after(now, 200, seldom, 15*seldom)
	}
	w.report()
	return w.news
}

// Pace returns when to ask for News again, unless Soon tells earlier.
func (w *Files) Pace() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.src == nil || w.again || len(w.doubted) > 0 || len(w.late) > 0 {
		return often
	}
	return calm
}

// ring handles events that wait, and tells Soon of changes. Then it waits a
// little: some files change all the time.
func (w *Files) ring(stop chan struct{}) {
	tell := true
	if w.mu.TryLock() { // who has it may be waiting for this call to end
		old := w.news
		w.listen()
		tell = w.news != old || w.again
		w.mu.Unlock()
	}
	if tell {
		select {
		case w.Soon <- struct{}{}:
		default:
		}
	}
	select {
	case <-stop:
	case <-time.After(often):
	}
}

// after returns when to do again what began at t0, so that it takes only one
// part in so many of the time.
func after(t0 time.Time, parts time.Duration, least, most time.Duration) time.Time {
	now := time.Now()
	return now.Add(min(max(least, parts*now.Sub(t0)), most))
}

func (w *Files) report() {
	if w.limit != nil && len(w.doubted) > 0 {
		w.once("limit", fmt.Sprintf("%v, so hcc checks %d of %d files itself all the time", w.limit, len(w.doubted), len(w.files)))
	}
}

func (w *Files) once(what, text string) {
	if !w.said[what] {
		w.said[what] = true
		w.say(text)
	}
}

// listen handles the events since the last call.
func (w *Files) listen() {
	dirty := map[*file]bool{}
	lost := w.src.read(func(e event) {
		for _, f := range w.own[e.id] {
			dirty[f] = true
			if e.gone {
				f.inode = 0
			}
		}
		d := w.folders[e.id]
		switch {
		case d == nil:
		case e.gone:
			w.again = true
		case e.any:
			for name, to := range d.steps {
				w.again = w.again || leads(d.path, name) != to
			}
			for _, files := range d.files {
				for _, f := range files {
					dirty[f] = true
				}
			}
		default:
			if to, ok := d.steps[e.name]; ok && leads(d.path, e.name) != to {
				w.again = true
			}
			for _, f := range d.files[e.name] {
				dirty[f] = true
			}
		}
	})
	for f := range dirty {
		f.heard = true
		w.update(f, true)
	}
	if lost {
		w.again = true
		w.once("lost", "more files changed at once than the system can tell, so hcc checked all of its files")
	}
}

// hear brings everything up to date. Unless all is true, it may leave what takes
// long for the next call.
func (w *Files) hear(all bool) {
	w.listen()
	if w.again && (all || time.Now().After(w.next)) {
		w.reset()
	}
	if len(w.late) > 0 && time.Since(w.lateAt) > grace {
		for _, f := range w.late {
			if !f.heard {
				w.distrust(f)
			}
		}
		w.late = nil
	}
}

// distrust has the files of a file system looked at all the time from now on.
func (w *Files) distrust(f *file) {
	w.doubt(f)
	var st syscall.Stat_t
	if stat(f.path, &st) != nil || w.silent[uint64(st.Dev)] {
		return
	}
	w.silent[uint64(st.Dev)] = true
	w.once("silent", fmt.Sprintf("the system gave no event for the save of %s, so hcc checks the files there itself all the time", filepath.Base(f.path)))
	w.reset()
}

func (w *Files) doubt(f *file) {
	if !f.doubted {
		f.doubted = true
		w.doubted = append(w.doubted, f)
	}
}

// reset watches all files anew.
func (w *Files) reset() {
	t0 := time.Now()
	w.src.close()
	w.ways, w.folders, w.paths, w.own = map[string]way{}, map[int]*folder{}, map[string]*folder{}, map[int][]*file{}
	w.again, w.doubted = false, nil
	var err error
	if w.src, err = open(w.ring); err != nil {
		w.limit = err
	}
	for _, f := range w.files {
		f.heard = true
		w.place(f)
		w.update(f, true)
	}
	w.next = after(t0, 5, 0, seldom)
}

// update looks at a file, and reports whether it differs from last time. After
// an event it looks closely: another file may be in its place now.
func (w *Files) update(f *file, closely bool) bool {
	w.looks++
	var st syscall.Stat_t
	if closely && f.real != "" && lstat(f.real, &st) == nil {
		if st.Mode&syscall.S_IFMT == syscall.S_IFLNK {
			w.again = true
		} else if (each || st.Nlink > 1) && st.Ino != f.inode {
			w.single(f, st.Ino)
		}
	}
	exists := stat(f.path, &st) == nil && st.Mode&syscall.S_IFMT != syscall.S_IFDIR
	var size, changed int64
	if exists {
		size, changed = st.Size, modified(&st)
		if !closely && !f.doubted && f.real != "" && st.Nlink > 1 && st.Ino != f.inode {
			f.heard = true // until now, a write by its other name gave no event
			w.single(f, st.Ino)
		}
	}
	if exists == f.exists && size == f.size && changed == f.changed {
		return false
	}
	f.exists, f.size, f.changed, f.stamp = exists, size, changed, Gone
	if exists {
		f.stamp = fmt.Sprint(size, changed)
	}
	w.news++
	return true
}

// single watches the file itself, for writes that its folder doesn't tell of.
func (w *Files) single(f *file, inode uint64) {
	id, err := w.src.file(f.real)
	if err != nil {
		w.failed(err)
		w.doubt(f)
		return
	}
	f.inode = inode
	if id == f.id {
		return
	}
	w.own[id] = append(w.own[id], f)
	if old := f.id; old != 0 {
		w.own[old] = slices.DeleteFunc(w.own[old], func(o *file) bool { return o == f })
		if len(w.own[old]) == 0 {
			delete(w.own, old)
			w.src.forget(old)
		}
	}
	f.id = id
}

func (w *Files) failed(err error) {
	switch {
	case errors.Is(err, errLimit):
		w.limit = err
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
		w.again = true // it changed just now
	}
}

const maxLinks = 40 // as in Linux

// place finds the folder that tells about a file.
func (w *Files) place(f *file) {
	f.real, f.doubted, f.id, f.inode = "", false, 0, 0
	path := f.path
	if !filepath.IsAbs(path) {
		here, _ := os.Getwd()
		path = join(here, path)
	}
	for range maxLinks {
		dir, name := split(path)
		v := w.way(dir, 0)
		if v.doubted {
			w.doubt(f)
		}
		if v.real == "" {
			return
		}
		d, to := w.folder(v.real, true), leads(v.real, name)
		link := to != "" && to[0] != 0
		if d == nil || d.far {
			w.doubt(f)
		}
		if d != nil && link {
			d.steps[name] = to
		} else if d != nil {
			d.files[name] = append(d.files[name], f)
		}
		if !link {
			f.real = join(v.real, name)
			break
		}
		path = join(v.real, to)
	}
	var st syscall.Stat_t
	if stat(f.path, &st) == nil && w.silent[uint64(st.Dev)] {
		w.doubt(f)
	}
}

// way follows the path of a folder, and watches each step. links counts the
// symbolic links so far.
func (w *Files) way(path string, links int) way {
	if v, ok := w.ways[path]; ok {
		return v
	}
	v := way{real: "/"}
	if path != "" {
		dir, name := split(path)
		v = w.way(dir, links)
		switch {
		case v.real == "" || name == "" || name == ".":
		case name == "..":
			v.real = filepath.Dir(v.real)
		default:
			v = w.step(v, name, links)
		}
	}
	w.ways[path] = v
	return v
}

func (w *Files) step(v way, name string, links int) way {
	d := w.folder(v.real, false)
	to := leads(v.real, name)
	if d != nil {
		d.steps[name] = to
	} else if w.limit != nil || !strings.HasPrefix(to, isFolder) {
		v.doubted = true
	}
	switch {
	case strings.HasPrefix(to, isFolder):
		return way{join(v.real, name), v.doubted}
	case to == "" || to == isFile || links == maxLinks:
		return way{"", v.doubted}
	}
	on := w.way(join(v.real, to), links+1)
	on.doubted = on.doubted || v.doubted
	return on
}

// folder watches a folder. It returns nil if that isn't possible.
func (w *Files) folder(path string, inside bool) *folder {
	d := w.paths[path]
	if d != nil && (d.inside || !inside) {
		return d
	}
	id, err := w.src.folder(path, inside)
	if err != nil {
		w.failed(err)
		return nil
	}
	if d = w.folders[id]; d == nil {
		var st syscall.Stat_t
		far := remote(path) || stat(path, &st) == nil && w.silent[uint64(st.Dev)]
		d = &folder{path: path, far: far, files: map[string][]*file{}, steps: map[string]string{}}
		w.folders[id] = d
	}
	d.inside = d.inside || inside || each
	w.paths[path] = d
	return d
}

const (
	isFile   = "\x00"
	isFolder = "\x00in" // and its inode
)

// leads returns where a symbolic link leads, one of the above, or "" if there is
// nothing.
func leads(dir, name string) string {
	p := join(dir, name)
	var st syscall.Stat_t
	if lstat(p, &st) != nil {
		return ""
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		return fmt.Sprint(isFolder, st.Ino)
	case syscall.S_IFLNK:
		if to, err := os.Readlink(p); err == nil {
			return to
		}
	}
	return isFile
}

func split(path string) (dir, name string) {
	i := strings.LastIndexByte(path, '/')
	return path[:max(i, 0)], path[i+1:]
}

func join(dir, path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return strings.TrimSuffix(dir, "/") + "/" + path
}

func lstat(path string, st *syscall.Stat_t) error {
	for {
		if err := syscall.Lstat(path, st); err != syscall.EINTR {
			return err
		}
	}
}

func stat(path string, st *syscall.Stat_t) error {
	for {
		if err := syscall.Stat(path, st); err != syscall.EINTR {
			return err
		}
	}
}
