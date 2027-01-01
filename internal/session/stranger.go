package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// strangers returns the functions with new parameters or a new result that may
// be called by something hcc has no source of. That would go on in the old way.
func (s *Session) strangers(mods []*module, patches []*link.Patch) (reasons []string, err error) {
	for i, p := range patches {
		for _, r := range p.Recast {
			if who, err := s.stranger(mods[i], r.Name, r.At, 1); err != nil {
				return nil, err
			} else if who != "" {
				reasons = append(reasons, fmt.Sprintf("the parameters or the result of %s changed, and %s", r.Name, who))
			}
		}
	}
	slices.Sort(reasons)
	return slices.Compact(reasons), nil
}

func (s *Session) stranger(m *module, name string, addr, size uint64) (string, error) {
	loads := false
	for _, o := range s.modules() {
		loads = loads || o.im.Loads
		code, data := make([]link.Stretch, len(o.im.Text)), make([]link.Stretch, len(o.im.Data))
		for i, p := range o.im.Text {
			code[i] = link.Stretch{Name: p.Name, Addr: p.Addr + o.at.Slide, Bytes: p.Bytes}
		}
		for i, p := range o.im.Data {
			b, err := s.Conn.Read(p.Addr+o.at.Slide, p.Size)
			if errors.Is(err, agent.ErrRefused) {
				return "hcc can't read all of " + p.Name + ", where something may use it", nil
			} else if err != nil {
				return "", err
			}
			data[i] = link.Stretch{Name: p.Name, Addr: p.Addr + o.at.Slide, Bytes: b}
		}
		to := []uint64{addr}
		if at, ok := o.im.Library.Slots[name]; ok {
			to = append(to, at+o.at.Slide) // the loader may not have written it yet
		}
		if at := o.prog.Stranger(code, data, o.at.Slide, size, to...); at != 0 {
			if n, ok := o.prog.Variable(at); ok {
				return n + ", which hcc has no source of, uses it", nil
			}
			return "something that hcc has no source of uses it", nil
		}
	}
	if !m.im.Library.Names[name] {
		return "", nil
	} else if loads {
		return "other code may have found it by its name (dlsym, dlopen)", nil
	}
	for _, l := range s.loaded {
		if !filepath.IsAbs(l.Path) || runtime.GOOS == "darwin" && system(l.Path) || slices.ContainsFunc(s.modules(), func(o *module) bool { return o.at.From == l.From }) {
			continue
		}
		if image.Imports(l.Path, name) {
			return filepath.Base(l.Path) + " may call it", nil
		}
	}
	return "", nil
}
