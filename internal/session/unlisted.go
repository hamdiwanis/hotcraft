package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// left looks for a file that hcc has no command for and that uses one of these
// headers. It keeps the constants and macros that it was built with. If they may
// be why other functions changed, that is a reason to refuse the patch.
func (q *search) left(files map[string]bool, patches []*link.Patch) (why, note string) {
	known := map[string]bool{}
	for _, u := range q.units {
		known[u.Source] = true
	}
	var headers []string
	for f := range files {
		if !known[f] && decl.Dialect(f) == "" {
			headers = append(headers, f)
		}
	}
	slices.Sort(headers)
	source, header := q.user(headers, known)
	if source == "" {
		return "", ""
	}
	source, header = filepath.Base(source), filepath.Base(header)
	for i, p := range patches {
		news := map[string]*obj.File{}
		for _, c := range q.parts[i].Changes {
			news[c.Source] = c.New
		}
		for _, r := range p.Redirects {
			if f := news[r.Source]; f != nil {
				if at := f.Places[r.Name].File; at != "" && !files[at] {
					return fmt.Sprintf("%s uses %s too, and isn't in %s", source, header, q.list()), ""
				}
			}
		}
	}
	return "", fmt.Sprintf("%s uses %s too, but isn't in %s. It keeps what it has from there: build and start the program again", source, header, q.list())
}

// user returns an unknown source of the program, or of a library, that was
// built with another text of one of the headers.
func (s *Session) user(headers []string, known map[string]bool) (source, header string) {
	if len(headers) == 0 {
		return "", ""
	}
	scan := &compdb.Scan{Read: func(path string) []byte { b, _ := os.ReadFile(path); return b }}
	v := s.view()
	for _, im := range s.allImages() {
		built := at(im.Path).changed
		for _, src := range im.Sources() {
			if known[src] || !filepath.IsAbs(src) || decl.Dialect(src) == "" || missing(src) {
				continue
			}
			u, _ := s.outsider(src)
			if u == nil {
				u = &unit{Entry: s.units[0].usual().For(src)}
			}
			uses, _ := scan.Headers(&u.Entry)
			for _, h := range headers {
				if slices.Contains(uses, h) && !v.since(h, built, at(h)) {
					return src, h
				}
			}
		}
	}
	return "", ""
}
