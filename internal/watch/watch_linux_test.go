package watch

import (
	"maps"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFullQueue(t *testing.T) {
	b, err := os.ReadFile("/proc/sys/fs/inotify/max_queued_events")
	must(t, err)
	size, err := strconv.Atoi(strings.TrimSpace(string(b)))
	must(t, err)
	dir := t.TempDir()
	files := []string{dir + "/a.c", dir + "/b.c", dir + "/sub/c.c"}
	for _, f := range files {
		write(t, f, "int a;")
	}
	w, said := deaf(t), 0
	w.lock(func() {
		w.say = func(text string) {
			if said++; said > 1 || !strings.Contains(text, "more files changed at once than the system can tell") {
				t.Errorf("message %d: %s", said, text)
			}
		}
	})
	before := w.Stamps(files)
	news := w.News()
	w.mu.Lock() // nobody reads events now
	for i := range size + 10 {
		must(t, os.Chmod(files[i%2], 0o600))
	}
	w.mu.Unlock()
	must(t, os.Rename(dir+"/sub", dir+"/sub2"))
	write(t, files[2], "int c;")
	for t0 := time.Now(); w.News() == news; time.Sleep(time.Millisecond) {
		if time.Since(t0) > seldom {
			t.Fatal("no news")
		}
	}
	now := plain(files)
	if got := w.Stamps(files); !maps.Equal(got, now) || maps.Equal(got, before) {
		t.Fatalf("%v, not %v", got, now)
	}
	if said != 1 {
		t.Error("no message")
	}
	news = w.News()
	write(t, files[2], "int c2;")
	if w.News() == news {
		t.Fatal("no news of the new folder")
	}
}

func TestLimits(t *testing.T) {
	add, start := addWatch, newQueue
	defer func() { addWatch, newQueue = add, start }()
	left := 0
	for _, c := range []struct {
		name   string
		queues bool
		left   int
		says   string
	}{
		{"queues", false, 100, "the system's limit for watching files is reached (fs.inotify.max_user_instances), so hcc checks 2 of 2 files itself all the time"},
		{"no watch", true, 0, "the system's limit for watching files is reached (fs.inotify.max_user_watches), so hcc checks 2 of 2 files itself all the time"},
		{"some watches", true, -1, "the system's limit for watching files is reached (fs.inotify.max_user_watches), so hcc checks 1 of 2 files itself all the time"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			files := []string{dir + "/a/a.c", dir + "/b/b.c"}
			for _, f := range files {
				write(t, f, "int a;")
			}
			if left = c.left; left < 0 {
				left = strings.Count(files[0], "/")
			}
			addWatch = func(fd int, path string, mask uint32) (int, error) {
				if left--; left < 0 {
					return -1, syscall.ENOSPC
				}
				return add(fd, path, mask)
			}
			newQueue = func(flags int) (int, error) {
				if !c.queues {
					return -1, syscall.EMFILE
				}
				return start(flags)
			}
			var said []string
			w := New(func(text string) { said = append(said, text) })
			defer w.end()
			w.lock(func() { w.net = time.Now().Add(time.Hour) })
			w.Stamps(files)
			for _, f := range files {
				news := w.News()
				write(t, f, "int a2;")
				for t0 := time.Now(); w.News() == news; time.Sleep(time.Millisecond) {
					if time.Since(t0) > time.Second {
						t.Fatalf("no news of %s", f)
					}
				}
			}
			for _, f := range files {
				write(t, f, "int a23;")
			}
			if got, now := w.Stamps(files), plain(files); !maps.Equal(got, now) {
				t.Fatalf("%v, not %v", got, now)
			}
			if len(said) != 1 || said[0] != c.says {
				t.Fatalf("said %q", said)
			}
		})
	}
}

// TestNoAccess has a folder that may not be read, but passed.
func TestNoAccess(t *testing.T) {
	add := addWatch
	defer func() { addWatch = add }()
	dir := t.TempDir()
	addWatch = func(fd int, path string, mask uint32) (int, error) {
		if path == dir {
			return -1, syscall.EACCES
		}
		return add(fd, path, mask)
	}
	write(t, dir+"/one/a.c", "int one;")
	write(t, dir+"/two/a.c", "int two two;")
	must(t, os.Symlink("one", dir+"/link"))
	files := []string{dir + "/link/a.c", dir + "/new/b.c"}
	w := deaf(t)
	w.Stamps(files)
	for _, do := range []func(){
		func() {
			must(t, os.Remove(dir+"/link"))
			must(t, os.Symlink("two", dir+"/link"))
		},
		func() { write(t, files[1], "int b;") },
	} {
		news := w.News()
		do()
		if !changed(w, news) {
			t.Fatal("no news")
		}
		if got, now := w.Stamps(files), plain(files); !maps.Equal(got, now) {
			t.Fatalf("%v, not %v", got, now)
		}
	}
}
