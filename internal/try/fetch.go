package try

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
)

var client = http.DefaultClient

func (a *archive) get(ctx context.Context, dir string, note func(string, ...any)) error {
	if !slices.ContainsFunc(a.files, func(f string) bool {
		_, err := os.Stat(filepath.Join(dir, path.Base(f)))
		return err != nil
	}) {
		return nil
	}
	note("fetching %s (%d MB)", a.url, a.size/1e6)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, "download"))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := a.download(ctx, f); err != nil {
		return err
	}
	return a.extract(f, dir)
}

func (a *archive) download(ctx context.Context, to io.Writer) error {
	c := *client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" {
			return errors.New("it leads to an address without https")
		}
		if len(via) > 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
	if err != nil {
		return err
	}
	r, err := c.Do(q)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", a.url, r.Status)
	}
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(to, sum), io.LimitReader(r.Body, a.size+1)); err != nil {
		return fmt.Errorf("%s: %w", a.url, err)
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil)); got != a.sha256 {
		return fmt.Errorf("%s isn't the file that hcc knows, so nothing of it was used: its checksum is %s instead of %s", a.url, got, a.sha256)
	}
	return nil
}

// extract never writes to a path that the archive chooses.
func (a *archive) extract(f *os.File, dir string) error {
	z, err := zip.NewReader(f, a.size)
	if err != nil {
		return err
	}
	for _, name := range a.files {
		if err := save(z, name, filepath.Join(dir, path.Base(name))); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func save(z *zip.Reader, name, to string) error {
	i := slices.IndexFunc(z.File, func(f *zip.File) bool { return f.Name == name && f.Mode().IsRegular() })
	if i < 0 {
		return errors.New("not in the archive")
	}
	r, err := z.File[i].Open()
	if err != nil {
		return err
	}
	defer r.Close()
	out, err := os.Create(to + ".part")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	return os.Rename(to+".part", to)
}
