package session

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/private"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

// What the compiler made of each file at the start is kept for the next run of hcc,
// which then only compiles what changed since.

const (
	shelfFormat = 1
	shelfSuffix = ".o.gz"
)

// tag is what is known of a kept object file besides its name, which stands for
// the source, the command and the compiler.
type tag struct {
	Is        []byte // what the source and everything together were
	Deps, All []string
	Hidden    bool // as in Session
}

// shelf returns the folder, or "" if nothing is to be kept.
func (s *Session) shelf() string {
	if s.settings.Keep <= 0 {
		return ""
	}
	dir := s.settings.KeepIn
	if dir == "" {
		cache, err := private.Cache()
		if err != nil {
			return ""
		}
		dir = filepath.Join(cache, "objects")
	}
	if os.MkdirAll(dir, 0o700) != nil || !private.Only(dir) {
		return ""
	}
	return dir
}

// spot returns where the object file of a unit is kept, or "".
func (s *Session) spot(ctx context.Context, u *unit) string {
	dir := s.shelf()
	if dir == "" || u.in != nil || !u.Plain() {
		return ""
	}
	clang, err := s.isClang(ctx, &u.Entry)
	if err != nil {
		return ""
	}
	args := u.AllTypes(u.Command("", ""), clang, false)
	compiler, err := s.identity(ctx, &u.Entry)
	if err != nil {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d %q %q %q %q %q\n", shelfFormat, u.Dir, u.Source, args, compiler, record.Environment(os.Environ()))
	for _, a := range args {
		if sum, ok := inOption(u, a); ok {
			fmt.Fprintf(h, "%q %x\n", a, sum)
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%x", h.Sum(nil)[:20])+shelfSuffix)
}

// inOption returns what is in a file that an option names, such as -specs=FILE.
func inOption(u *unit, option string) (sum []byte, ok bool) {
	_, value, _ := strings.Cut(option, "=")
	for _, f := range []string{option, value} {
		if f == "" {
			continue
		} else if !filepath.IsAbs(f) {
			f = filepath.Join(u.Dir, f)
		}
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && f != u.Source {
			b, _ := os.ReadFile(f)
			sum := sha256.Sum256(b)
			return sum[:], true
		}
	}
	return nil, false
}

// identity tells compilers apart: an update may change only the program that the
// command runs.
func (s *Session) identity(ctx context.Context, e *compdb.Entry) (string, error) {
	c := e.Compiler()
	k := strings.Join(c, " ")
	if is, ok := s.compilers.Load(k); ok {
		return is.(string), nil
	}
	var out strings.Builder
	for _, a := range []string{"--version", "-print-prog-name=cc1", "-print-prog-name=cc1plus"} {
		cmd := child.Alone(exec.Command(c[0], append(slices.Clone(c[1:]), a)...))
		var said bytes.Buffer
		cmd.Dir, cmd.Stdout = e.Dir, &said
		if err := child.Run(ctx, cmd); err != nil {
			return "", err
		}
		out.Write(said.Bytes())
		if p := strings.TrimSpace(said.String()); filepath.IsAbs(p) {
			fmt.Fprintln(&out, versions([]string{p})[p])
		}
	}
	s.compilers.Store(k, out.String())
	return out.String(), nil
}

// fromShelf returns what an earlier hcc compiled of the same.
func (s *Session) fromShelf(ctx context.Context, u *unit) (c compiled, ok bool) {
	path := s.spot(ctx, u)
	if path == "" {
		return c, false
	}
	f, err := os.Open(path)
	if err != nil {
		return c, false
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return c, false
	}
	var l tag
	r := bufio.NewReader(z)
	if line, err := r.ReadBytes('\n'); err != nil || json.Unmarshal(line, &l) != nil || len(l.All) == 0 {
		return c, false
	}
	if is, ok := s.view().of(u, l.Deps, l.All); !ok || !bytes.Equal(is[:], l.Is) {
		return c, false
	}
	dir, err := s.within("o", func(dir string) error {
		o := filepath.Join(dir, "a.o")
		if err := unpack(r, o); err != nil {
			return err
		}
		if l.Hidden {
			s.hidden.Store([2]string{u.Source, u.Options()}, true)
		}
		c, err = s.read(compiled{deps: l.Deps, all: l.All}, o, u, nil, "")
		return s.complete(ctx, &c, u, err)
	})
	os.RemoveAll(dir)
	if err != nil {
		return compiled{}, false
	}
	now := time.Now()
	os.Chtimes(path, now, now) // what nobody used for long goes first
	c.kept = true
	return c, true
}

func unpack(r io.Reader, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

// toShelf keeps an object file for the next run.
func (s *Session) toShelf(u *unit, c compiled, object []byte, is [sha256.Size]byte) {
	path := s.spot(s.ctx, u)
	if path == "" || c.kept || c.part != nil {
		return
	}
	line, err := json.Marshal(tag{is[:], c.deps, c.all, s.hidesCxx(u)})
	if err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), "new*")
	if err != nil {
		return
	}
	z, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	_, err = z.Write(append(line, '\n'))
	_, oerr := z.Write(object)
	if errors.Join(err, oerr, z.Close(), f.Close()) != nil || os.Rename(f.Name(), path) != nil {
		os.Remove(f.Name())
		return
	}
	s.shelved.Store(true)
}

// compileKept compiles a unit, if no earlier hcc did. same tells whether the files are
// still those that it is about.
func (s *Session) compileKept(ctx context.Context, u *unit, same func() bool) (compiled, error) {
	if c, ok := s.fromShelf(ctx, u); ok {
		return c, nil
	}
	began := time.Now()
	c, err := s.compileWith(ctx, u, nil, "", "")
	if err != nil || len(c.all) == 0 {
		return c, err
	}
	v := s.view()
	if is, ok := v.of(u, c.deps, c.all); ok && v.latest <= began.Add(-coarse).UnixNano() && same() {
		s.toShelf(u, c, c.object, is)
	}
	return c, nil
}

// tidyShelf deletes what wasn't used for longest if there is too much.
func (s *Session) tidyShelf() {
	if !s.shelved.Swap(false) {
		return
	}
	if dir := s.shelf(); dir != "" {
		tidy(dir, s.settings.Keep)
	}
}

func tidy(dir string, most int64) {
	list, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []fs.FileInfo
	for _, e := range list {
		fi, err := e.Info()
		if err != nil {
			continue
		} else if !strings.HasSuffix(e.Name(), shelfSuffix) {
			if time.Since(fi.ModTime()) > time.Hour { // another hcc was killed while it wrote that
				os.Remove(filepath.Join(dir, e.Name()))
			}
			continue
		}
		files = append(files, fi)
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int {
		return cmp.Or(b.ModTime().Compare(a.ModTime()), strings.Compare(a.Name(), b.Name()))
	})
	size := int64(0)
	for _, fi := range files {
		if size += fi.Size(); size > most {
			os.Remove(filepath.Join(dir, fi.Name()))
		}
	}
}
