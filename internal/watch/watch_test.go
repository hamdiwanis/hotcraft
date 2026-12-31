package watch

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(text), 0o644))
}

func save(t *testing.T, path, text string) {
	t.Helper()
	write(t, path+"~", text)
	must(t, os.Rename(path+"~", path))
}

// deaf is a set that has only events to go by, and no regular check of all.
func deaf(t *testing.T) *Files {
	w := New(func(text string) { t.Errorf("unexpected message: %s", text) })
	w.lock(func() { w.net = time.Now().Add(time.Hour) })
	t.Cleanup(w.end)
	return w
}

func (w *Files) lock(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
}

func (w *Files) end() { w.lock(w.src.close) }

func plain(files []string) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		out[f] = Gone
		if fi, err := os.Stat(f); err == nil && !fi.IsDir() {
			out[f] = fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return out
}

func changed(w *Files, news int) bool {
	for t0 := time.Now(); time.Since(t0) < 3*time.Second; time.Sleep(time.Millisecond) {
		if w.News() != news {
			return true
		}
	}
	return false
}

func TestNews(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, dir string)
	}{
		{"write in place", func(t *testing.T, dir string) { write(t, dir+"/src/a.c", "int a2;") }},
		{"rename", func(t *testing.T, dir string) { save(t, dir+"/src/a.c", "int a2;") }},
		{"delete", func(t *testing.T, dir string) { must(t, os.Remove(dir+"/src/a.c")) }},
		{"make", func(t *testing.T, dir string) { write(t, dir+"/src/missing.c", "int m;") }},
		{"make with its folders", func(t *testing.T, dir string) { write(t, dir+"/new/er/n.c", "int n;") }},
		{"new time", func(t *testing.T, dir string) {
			must(t, os.Chtimes(dir+"/src/a.c", time.Unix(1, 0), time.Unix(1, 0)))
		}},
		{"write through a link", func(t *testing.T, dir string) { write(t, dir+"/links/file.c", "int a2;") }},
		{"write behind a link", func(t *testing.T, dir string) { save(t, dir+"/far/f.c", "int f2;") }},
		{"write behind a linked folder", func(t *testing.T, dir string) { save(t, dir+"/far/g.c", "int g2;") }},
		{"write by another name", func(t *testing.T, dir string) { write(t, dir+"/hard/other", "int h2;") }},
		{"another link", func(t *testing.T, dir string) {
			must(t, os.Symlink("../src/b.c", dir+"/links/file.c~"))
			must(t, os.Rename(dir+"/links/file.c~", dir+"/links/file.c"))
		}},
		{"another linked folder", func(t *testing.T, dir string) {
			must(t, os.Remove(dir+"/links/folder"))
			must(t, os.Symlink(dir+"/far2", dir+"/links/folder"))
		}},
		{"a file for a link", func(t *testing.T, dir string) { save(t, dir+"/links/file.c", "int l;") }},
		{"a moved folder", func(t *testing.T, dir string) { must(t, os.Rename(dir+"/src", dir+"/src2")) }},
		{"a folder that comes back", func(t *testing.T, dir string) {
			must(t, os.RemoveAll(dir+"/src"))
			write(t, dir+"/src/a.c", "int a2;")
		}},
		{"a moved folder above", func(t *testing.T, dir string) { must(t, os.Rename(dir, dir+"2")) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			top, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			dir := top + "/p"
			for i, f := range []string{"src/a.c", "src/b.c", "far/f.c", "far/g.c", "far2/g.c", "hard/h.c"} {
				write(t, dir+"/"+f, strings.Repeat(" ", 100+i))
			}
			must(t, os.Mkdir(dir+"/links", 0o755))
			must(t, os.Symlink("../src/a.c", dir+"/links/file.c"))
			must(t, os.Symlink("behind.c", dir+"/links/twice.c"))
			must(t, os.Symlink(dir+"/far/f.c", dir+"/links/behind.c"))
			must(t, os.Symlink(dir+"/far", dir+"/links/folder"))
			must(t, os.Link(dir+"/hard/h.c", dir+"/hard/other"))
			files := []string{
				dir + "/src/a.c", dir + "/src/missing.c", dir + "/new/er/n.c", dir + "/hard/h.c",
				dir + "/links/file.c", dir + "/links/twice.c", dir + "/links/folder/g.c", dir + "/links/../src/b.c",
			}
			w := deaf(t)
			before := w.Stamps(files)
			if now := plain(files); !maps.Equal(before, now) {
				t.Fatalf("at first: %v, not %v", before, now)
			}
			news := w.News()
			if w.News() != news {
				t.Fatal("news without a change")
			}
			c.do(t, dir)
			if !changed(w, news) {
				t.Fatal("no news")
			}
			now := plain(files)
			if maps.Equal(before, now) {
				t.Fatal("the test changed nothing")
			}
			if got := w.Stamps(files); !maps.Equal(got, now) {
				t.Fatalf("%v, not %v", got, now)
			}
		})
	}
}

func TestCheckout(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	files := []string{dir + "/a.c", dir + "/only/one.c", dir + "/both/deep/b.c", dir + "/both/c.c"}
	git("init", "-q", "-b", "one")
	write(t, files[0], "int a;")
	write(t, files[1], "int one;")
	write(t, files[2], "int b;")
	git("add", ".")
	git("commit", "-qm", "one")
	git("checkout", "-qb", "two")
	git("rm", "-qr", "only")
	write(t, files[0], "int a2;")
	write(t, files[2], "int b2;")
	write(t, files[3], "int c;")
	git("add", ".")
	git("commit", "-qm", "two")

	w := deaf(t)
	w.Stamps(files)
	for _, to := range []string{"one", "two", "one"} {
		news := w.News()
		git("checkout", "-q", to)
		if !changed(w, news) {
			t.Fatalf("checkout of %s: no news", to)
		}
		if got, now := w.Stamps(files), plain(files); !maps.Equal(got, now) {
			t.Fatalf("checkout of %s: %v, not %v", to, got, now)
		}
	}
}

// TestLikeLooking does things at random, and compares with a look at each file.
func TestLikeLooking(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	dir := t.TempDir()
	dirs := []string{"a", "b", "a/c", "a/c/d", "b/e"}
	names := []string{"x", "y", "z"}
	var files []string
	for _, d := range append(dirs, ".") {
		for _, n := range names {
			files = append(files, dir+"/"+d+"/"+n)
		}
	}
	any := func(of []string) string { return of[r.IntN(len(of))] }
	some := func() string {
		if r.IntN(2) == 0 {
			return dir + "/" + any(dirs)
		}
		return any(files)
	}
	w := deaf(t)
	seen := w.Stamps(files)
	for i := range 500 {
		var did string
		news := w.News()
		for range 1 + r.IntN(3) {
			a, b := some(), some()
			switch k := r.IntN(9); k {
			case 0, 1, 2:
				did += fmt.Sprintln("write", a, os.WriteFile(a, make([]byte, r.IntN(1000)), 0o644))
			case 3, 4:
				did += fmt.Sprintln("mkdir", a, os.MkdirAll(a, 0o755))
			case 5:
				did += fmt.Sprintln("remove", a, os.RemoveAll(a))
			case 6, 7:
				did += fmt.Sprintln("rename", a, b, os.Rename(a, b))
			case 8:
				did += fmt.Sprintln("symlink", a, b, os.Symlink(a, b))
			}
		}
		if runtime.GOOS != "linux" {
			time.Sleep(20 * time.Millisecond)
		}
		now := plain(files)
		if !maps.Equal(now, seen) && !changed(w, news) {
			t.Fatalf("step %d: no news of\n%s", i, did)
		}
		if seen = w.Stamps(files); !maps.Equal(seen, now) {
			for f := range now {
				if seen[f] != now[f] {
					t.Errorf("step %d: %s is %q, not %q, after\n%s", i, f, seen[f], now[f], did)
				}
			}
			return
		}
	}
}

// TestLaterName writes to a file by a second name that it got while watched. Only
// the regular check can find the first such save.
func TestLaterName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, other := dir+"/a/a.c", dir+"/other"
	write(t, f, "int a;")
	w := deaf(t)
	w.Stamps([]string{f})
	news := w.News()
	must(t, os.Link(f, other))
	write(t, other, "int a2;")
	w.lock(func() { w.net = time.Time{} })
	if !changed(w, news) {
		t.Fatal("the regular check found nothing")
	}
	time.Sleep(grace + time.Second)
	news = w.News()
	write(t, other, "int a23;")
	if !changed(w, news) {
		t.Fatal("no news")
	}
	if got, now := w.Stamps([]string{f}), plain([]string{f}); !maps.Equal(got, now) {
		t.Fatalf("%v, not %v", got, now)
	}
}

func TestLooksOnlyWhereNeeded(t *testing.T) {
	dir := t.TempDir()
	var files []string
	for i := range 2000 {
		files = append(files, fmt.Sprintf("%s/%d/%d.c", dir, i%20, i))
		write(t, files[i], "int a;")
	}
	w := deaf(t)
	w.Stamps(files)
	w.lock(func() { w.looks = 0 })
	for range 100 {
		w.News()
	}
	w.lock(func() {
		if w.looks != 0 {
			t.Errorf("%d looks at files while nothing happened", w.looks)
		}
	})
	news := w.News()
	write(t, files[7], "int a2;")
	if !changed(w, news) {
		t.Fatal("no news")
	}
	w.Stamps(files)
	w.lock(func() {
		if most := 2000 / 20; w.looks == 0 || w.looks > most {
			t.Errorf("%d looks for one save", w.looks)
		}
	})
}

func TestSoon(t *testing.T) {
	f := t.TempDir() + "/a.c"
	write(t, f, "int a;")
	w := deaf(t)
	w.Stamps([]string{f})
	quiet := func() bool {
		select {
		case <-w.Soon:
			w.News()
			return false
		case <-time.After(5 * often):
			return true
		}
	}
	for t0 := time.Now(); !quiet(); {
		if time.Since(t0) > 5*time.Second {
			t.Fatal("it tells of something all the time")
		}
	}
	if d := w.Pace(); d != calm {
		t.Errorf("News is asked every %v", d)
	}
	for i := range 3 {
		news := w.News()
		write(t, f, strings.Repeat(" ", i))
		select {
		case <-w.Soon:
		case <-time.After(5 * time.Second):
			t.Fatal("it told nothing")
		}
		if !changed(w, news) {
			t.Fatal("no news")
		}
		if i == 1 {
			w.lock(w.reset)
		}
	}
}

// quietly returns a function that writes to a file without an event.
func quietly(t *testing.T, path string) func(w *Files, c byte) {
	write(t, path, strings.Repeat(" ", 100))
	fd, err := os.OpenFile(path, os.O_RDWR, 0)
	must(t, err)
	t.Cleanup(func() { fd.Close() })
	return func(w *Files, c byte) {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		defer mute(t, w)()
		m, err := syscall.Mmap(int(fd.Fd()), 0, 100, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
		must(t, err)
		m[0] = c
		flush(t, m)
		must(t, syscall.Munmap(m))
		must(t, fd.Sync())
	}
}

func TestFresh(t *testing.T) {
	files := []string{t.TempDir() + "/a.c"}
	change := quietly(t, files[0])
	w := deaf(t)
	before := w.Stamps(files)
	change(w, 'a')
	now := plain(files)
	if maps.Equal(before, now) {
		t.Fatal("the test changed nothing")
	}
	news := w.News()
	if got := w.Fresh(files); !maps.Equal(got, now) {
		t.Fatalf("%v, not %v", got, now)
	}
	if w.News() == news {
		t.Fatal("no news")
	}
}

// TestNet has a save without an event: the regular check finds it, and from then
// on, the files there are looked at all the time.
func TestNet(t *testing.T) {
	t.Parallel()
	var said []string
	w := New(func(text string) { said = append(said, text) })
	defer w.end()
	f := t.TempDir() + "/a.c"
	change := quietly(t, f)
	w.Stamps([]string{f})
	for i, most := range []time.Duration{seldom + time.Second, time.Second} {
		news, t0 := w.News(), time.Now()
		change(w, byte('a'+i))
		for w.News() == news {
			if time.Since(t0) > most {
				t.Fatalf("save %d: no news after %v", i, most)
			}
			time.Sleep(10 * time.Millisecond)
		}
		for t0 := time.Now(); len(said) == 0 && time.Since(t0) < 2*grace; time.Sleep(10 * time.Millisecond) {
			w.News()
		}
		if len(said) != 1 || !strings.Contains(said[0], "no event for the save of a.c") {
			t.Fatalf("save %d: said %q", i, said)
		}
	}
}

// TestLateEvent has a save that is seen before its event: the system is still at
// it, which takes long on a busy machine.
func TestLateEvent(t *testing.T) {
	t.Parallel()
	f := t.TempDir() + "/a.c"
	change := quietly(t, f)
	w := deaf(t)
	w.Stamps([]string{f})
	change(w, 'a')
	w.lock(func() { w.net = time.Time{} })
	w.News()
	time.Sleep(grace / 2)
	w.News()
	write(t, f, strings.Repeat(" ", 100))
	for t0 := time.Now(); time.Since(t0) < grace; time.Sleep(10 * time.Millisecond) {
		w.News()
	}
	w.lock(func() {
		if len(w.doubted) > 0 {
			t.Error("the file isn't trusted")
		}
	})
}
