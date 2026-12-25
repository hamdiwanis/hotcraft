package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/record"
)

var defaultCC = map[string]string{"darwin": "clang"}[runtime.GOOS]

func init() {
	if defaultCC == "" {
		defaultCC = "gcc"
	}
}

type tool struct {
	dir, root, hcc string
	cc             string
	now, verbose   bool
	only           []string
}

func (t *tool) cxx() string {
	return strings.Replace(strings.Replace(t.cc, "gcc", "g++", 1), "clang", "clang++", 1)
}

// fetch clones a program at its pinned commit, or puts an earlier clone back
// to it. What was built there stays.
func (t *tool) fetch(p *program, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := t.sh(t.dir, "git -c advice.detachedHead=false clone -q --depth 1 -b "+p.tag+" https://github.com/"+p.repo+" "+quote(dir)); err != nil {
			return err
		}
	}
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	if h := strings.TrimSpace(string(head)); h != p.commit {
		return fmt.Errorf("%s is at %s instead of %s", dir, h, p.commit)
	}
	return errors.Join(putBack(dir), t.sh(dir, "git checkout -q ."))
}

// edited holds what the edited files were before. git can't put back those that
// the build made, such as SQLite's shell.c.
const edited = ".git/edited"

func keep(dir, file string) error {
	kept := filepath.Join(dir, edited, file)
	if _, err := os.Stat(kept); err == nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(kept+partly, b, 0o644); err != nil {
		return err
	}
	return os.Rename(kept+partly, kept)
}

const partly = ".partly"

func putBack(dir string) error {
	from := filepath.Join(dir, edited)
	if _, err := os.Stat(from); err != nil {
		return nil
	}
	err := filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, partly) {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, file), b, 0o644)
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(from)
}

// sh runs a command line and shows its output if it fails.
func (t *tool) sh(dir, line string) error { return t.shWith(os.Environ(), dir, line) }

func (t *tool) shWith(env []string, dir, line string) error {
	cmd := exec.Command("sh", "-c", line)
	cmd.Dir = dir
	jobs := os.Getenv("JOBS")
	if jobs == "" {
		jobs = strconv.Itoa(max(2, runtime.NumCPU()-1))
	}
	cmd.Env = append(env, "JOBS="+jobs, "CC="+t.cc, "CXX="+t.cxx())
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > 4000 {
			out = out[len(out)-4000:]
		}
		return fmt.Errorf("%s: %w\n%s", line, err, out)
	}
	return nil
}

// record builds a program like hcc does with -build, and returns what hcc
// learned about its commands. The first time nothing may be built yet.
func (r *run) record() (string, error) {
	marker := filepath.Join(r.dir, ".git", "recorded")
	if _, err := os.Stat(marker); err != nil {
		if err := r.sh(r.dir, "git clean -fdxq"); err != nil {
			return "", err
		}
		if err := r.before(); err != nil {
			return "", err
		}
	}
	rec, err := record.Open(context.Background(), r.dir)
	if err != nil {
		return "", err
	}
	env, err := rec.Begin()
	if err != nil {
		return "", err
	}
	if err := errors.Join(r.shWith(env, r.dir, r.p.build), rec.End()); err != nil {
		return "", err
	}
	return rec.Path, os.WriteFile(marker, nil, 0o644)
}

func (r *run) before() error {
	if r.p.before == nil {
		return nil
	}
	return r.p.before(r)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// unzip returns a file of an archive, which is downloaded once.
func (t *tool) unzip(url, sum, name string) ([]byte, error) {
	path := filepath.Join(t.dir, filepath.Base(url))
	b, err := os.ReadFile(path)
	if err != nil {
		r, err := http.Get(url)
		if err != nil {
			return nil, err
		}
		defer r.Body.Close()
		if b, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != sum {
		return nil, fmt.Errorf("%s has the checksum %s", url, got)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
