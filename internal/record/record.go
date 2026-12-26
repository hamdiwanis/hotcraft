// Package record finds out how a program is compiled by watching its build.
package record

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/private"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

//go:embed lib/record.c
var library []byte

// It is kept between runs, because a build only runs what is out of date.
type Recorder struct {
	Path  string // of the recording
	lib   string // for preloading, or empty
	own   []string
	log   string
	began time.Time
}

const (
	fileName = "recorded-commands"
	logVar   = "HOTCRAFT_RECORD" // also in lib/record.c
)

func Is(path string) bool { return filepath.Base(path) == fileName }

func Open(ctx context.Context, folder string) (*Recorder, error) {
	cache, err := private.Cache()
	if err != nil {
		return nil, err
	}
	if folder, err = filepath.Abs(folder); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(real(folder)))
	dir := filepath.Join(cache, "builds", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	r := &Recorder{Path: filepath.Join(dir, fileName)}
	// macOS lets no library into its make and cc.
	if runtime.GOOS == "linux" && os.Getenv("HOTCRAFT_RECORD_WITH") != "links" {
		if r.lib, err = agent.Compile(ctx, "recorder", recorder()); err != nil {
			return nil, err
		}
	}
	for _, v := range []string{"CC", "CXX"} {
		if f := strings.Fields(os.Getenv(v)); len(f) > 0 {
			r.own = append(r.own, filepath.Base(f[0]))
		}
	}
	return r, nil
}

// End has to follow.
func (r *Recorder) Begin() ([]string, error) {
	tmp, err := private.Temporary()
	if err != nil {
		return nil, err
	}
	r.log = filepath.Join(tmp, "hotcraft-log")
	if err := os.WriteFile(r.log, nil, 0o600); err != nil {
		return nil, err
	}
	fi, err := os.Stat(r.log) // time.Now() can be ahead of the times of files
	if err != nil {
		return nil, err
	}
	r.began = fi.ModTime()
	env := append(os.Environ(), logVar+"="+r.log)
	if r.lib == "" {
		return r.links(env)
	}
	lib, err := agent.Preload(r.lib, tmp)
	if err != nil {
		private.Remove(tmp)
		return nil, err
	}
	// It insists on being first, but this library replaces nothing.
	return append(env, Join("LD_PRELOAD", lib), Join("ASAN_OPTIONS", "verify_asan_link_order=0")), nil
}

func Join(name, entry string) string {
	if old := os.Getenv(name); old != "" {
		entry += ":" + old
	}
	return name + "=" + entry
}

func (r *Recorder) End() error {
	log, err := os.ReadFile(r.log)
	private.Remove(filepath.Dir(r.log))
	if err != nil {
		return err
	}
	return change(r.Path, func(all made) { all.add(commands(log), r.own, r.began) })
}

func (m made) add(commands []*command, own []string, began time.Time) {
	now := made{}
	for _, c := range commands {
		for from, to := range c.copies() {
			from = real(from)
			p := now[from]
			if old := m[from]; p == nil && old != nil && old.unchanged(from) {
				p = old
			}
			if p != nil {
				p := *p
				p.path = real(to)
				now[p.path] = &p
			}
		}
		for _, p := range c.products(own) {
			p.path = real(p.path)
			was := now[p.path]
			if was != nil && p.rank < was.rank {
				continue
			}
			if was = cmp.Or(was, m[p.path]); was != nil && p.adds {
				p.In = append(p.In, was.In...)
			}
			now[p.path] = p
		}
	}
	for path, p := range now {
		// If the file is older, or still what an earlier command made, this one failed.
		old := m[path]
		if p.stamp(path); p.Changed != 0 && (p.Changed < began.UnixNano() || old != nil && old.unchanged(path)) {
			continue
		}
		m[path] = p
	}
	for _, p := range now {
		for i, in := range p.In {
			p.In[i] = real(in)
		}
		slices.Sort(p.In)
		p.In = slices.DeleteFunc(slices.Compact(p.In), func(in string) bool { return m[in] == nil })
	}
	maps.DeleteFunc(m, func(path string, p *product) bool {
		if len(p.Compiles) == 0 {
			return !exists(path)
		}
		// What a configure script compiles is gone by now.
		return !slices.ContainsFunc(p.Compiles, func(c compile) bool { return exists(c.Source) })
	})
}

// by path
type made map[string]*product

func read(path string) (made, error) {
	b, err := trust.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return made{}, nil
	} else if err != nil {
		return nil, err
	}
	all := made{}
	if json.Unmarshal(b, &all) != nil {
		return made{}, nil // from another version: as good as none
	}
	return all.usable(), nil
}

func change(path string, edit func(made)) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	all, err := read(path)
	if err != nil {
		return err
	}
	edit(all)
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func real(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(dir, filepath.Base(path))
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (p *product) stamp(path string) {
	p.Size, p.Changed = 0, 0
	if fi, err := os.Stat(path); err == nil {
		p.Size, p.Changed = fi.Size(), fi.ModTime().UnixNano()
	}
}

func (p *product) unchanged(path string) bool {
	now := &product{}
	now.stamp(path)
	return now.Changed != 0 && now.Size == p.Size && now.Changed == p.Changed
}
