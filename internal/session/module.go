package session

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

type used struct {
	name string
	*pch
}

// withModules adds the interfaces that a source imports to a command that
// writes into dir. They have to be released.
func (s *Session) withModules(ctx context.Context, e *compdb.Entry, args []string, dir string) (_ []string, uses []used, err error) {
	if !e.Modular {
		return args, nil, nil
	}
	clang, err := s.isClang(ctx, e)
	if err != nil {
		return nil, nil, err
	}
	if uses, err = s.imported(ctx, e); err != nil {
		return nil, nil, err
	}
	args, err = e.WithModules(args, all(uses, map[string]string{}), filepath.Join(dir, "map"), filepath.Join(dir, "a.gcm"), clang)
	if err != nil {
		s.releaseAll(uses)
		return nil, nil, err
	}
	return args, uses, nil
}

// What imported returns has to be released.
func (s *Session) imported(ctx context.Context, e *compdb.Entry) (uses []used, err error) {
	if e.Rewired() {
		return nil, &link.Restart{Reasons: []string{filepath.Base(e.Source) + " imports or exports other modules than in the build"}}
	}
	for _, m := range e.Imports {
		if m.From == nil {
			continue
		}
		p, err := s.shared().current(ctx, m.From.SameModule(), s.finds(m.From), func(ctx context.Context, known []string) (*pch, error) {
			return s.compileModule(ctx, m.From, append(known, m.From.Source))
		})
		if err != nil {
			s.releaseAll(uses)
			return nil, err
		}
		uses = append(uses, used{m.Name, p})
	}
	return uses, nil
}

func (s *Session) releaseAll(uses []used) {
	for _, m := range uses {
		s.shared().release(m.pch)
	}
}

func all(uses []used, files map[string]string) map[string]string {
	for _, m := range uses {
		files[m.name] = m.file
		all(m.uses, files)
	}
	return files
}

func (s *Session) compileModule(ctx context.Context, e *compdb.Entry, known []string) (p *pch, err error) {
	_, err = s.within("m", func(dir string) (err error) {
		p, err = s.compileModuleIn(ctx, dir, e, known)
		return err
	})
	return p, err
}

func (s *Session) compileModuleIn(ctx context.Context, dir string, e *compdb.Entry, known []string) (p *pch, err error) {
	p = &pch{}
	defer func() {
		if err != nil {
			s.releaseAll(p.uses)
		}
	}()
	if p.clang, err = s.isClang(ctx, e); err != nil {
		return p, err
	}
	began, before := time.Now(), versions(known)
	if p.uses, err = s.imported(ctx, e); err != nil {
		return p, err
	}
	deps := filepath.Join(dir, "d")
	args, out := e.CompileModule(dir, deps, p.clang)
	p.file = out
	if args, err = e.WithModules(args, all(p.uses, map[string]string{}), filepath.Join(dir, "map"), out, p.clang); err != nil {
		return p, err
	}
	if err = s.compiler(ctx, e, args); errors.Is(err, errSlow) {
		return p, s.tooSlow(e.Source, e.Dir)
	} else if err != nil {
		return p, err
	}
	if p.deps, p.all, err = s.deps(deps, e); err != nil {
		return p, err
	}
	p.deps, p.all = merge(p.deps, []string{e.Source}), merge(p.all, []string{e.Source})
	for _, m := range p.uses {
		p.deps, p.all = merge(p.deps, m.deps), merge(p.all, m.all)
	}
	s.date(p, e, before, began)
	return p, s.sameMacros(ctx, e, p.deps)
}
