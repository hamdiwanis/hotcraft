package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/apart"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// setUpTime is how long a new global may take to be set up. Tests wait less.
func setUpTime() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HOTCRAFT_SETUP")); err == nil {
		return d
	}
	return 10 * time.Second
}

// SetUpEnded means that the program ended while a new global was set up.
type SetUpEnded struct{ Global string }

func (e *SetUpEnded) Error() string {
	return "the program ended while the new global " + e.Global + " was set up"
}

// starting is a patch that was written, but whose new globals aren't set up yet.
type starting struct {
	in *module
	*link.Patch
}

// started sets up new globals. If one took too long, the next save goes on
// waiting for it: nothing may be set up twice.
func (s *Session) started() error {
	for len(s.starting) > 0 {
		p, library := s.starting[0], uint64(0)
		if p.in != s.exe {
			library = p.in.at.From
		}
		globals := strings.Join(demangle(p.Fresh), ", ")
		m, err := s.Conn.Hold(false, setUpTime())
		for done := m.Ready; err == nil && (!done || len(p.Inits) > 0); {
			if !done {
				return &link.Restart{Reasons: []string{"setting up the new global " + globals + " takes too long"}}
			}
			f := p.Inits[0]
			p.Inits = p.Inits[1:]
			done, err = s.Conn.Call(f, 0, setUpTime(), library)
		}
		if errors.Is(err, agent.ErrClosed) {
			return err
		} else if err != nil {
			return &SetUpEnded{globals}
		}
		p.Keep()
		s.starting = s.starting[1:]
		if err := s.Conn.Own(p.in.at.From, "the new global "+globals+" was only set up in the program itself"); err != nil {
			return err
		}
	}
	return nil
}

// setApart compiles again what sets up new globals, where the compiler has
// put it into one function with what already ran.
func (s *Session) setApart(m *module, p *part, c *link.Change, saved bool) error {
	names := m.prog.Unsplit(*c)
	if len(names) == 0 {
		return nil
	}
	var err error
	if m.prog.Optimised[c.Source] {
		err = errors.New("the file is optimised")
	} else {
		c.Apart, err = s.apart(p.unit, p.next, names)
	}
	if !p.unit.current() {
		if saved {
			return ErrStale
		}
		err = errors.New("the file has changed since")
	}
	if err != nil {
		c.Why = fmt.Sprintf("the new global %s can't be set up apart from the file's others: %s", strings.Join(names, ", "), first(err))
	}
	return nil
}

func (s *Session) apart(u *unit, c compiled, names []string) (*obj.File, error) {
	var vars []apart.Var
	for _, n := range names {
		v, err := declared(c, n)
		if err != nil {
			return nil, err
		}
		vars = append(vars, v)
	}
	dir, err := os.MkdirTemp(s.tmp, "o")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src, o := filepath.Join(dir, "a.ii"), filepath.Join(dir, "a.o")
	args, p, err := s.withHeader(s.ctx, u, u.Preprocess(src))
	if err != nil {
		return nil, err
	}
	defer s.shared().release(p)
	args, uses, err := s.withModules(s.ctx, &u.Entry, args, dir)
	if err != nil {
		return nil, err
	}
	defer s.releaseAll(uses)
	if err := s.compiler(s.ctx, &u.Entry, args); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	text, err := apart.Mark(string(b), u.Dir, vars, link.Apart)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(src, []byte(text), 0o600); err != nil {
		return nil, err
	}
	if args, uses, err = s.withModules(s.ctx, &u.Entry, u.CommandFor(src, o), dir); err != nil {
		return nil, err
	}
	defer s.releaseAll(uses)
	if err := s.compiler(s.ctx, &u.Entry, args); err != nil {
		return nil, err
	}
	f, err := obj.Open(o)
	if err != nil {
		return nil, err
	}
	return f.Follow(c.file), nil
}

// declared finds the declaration of a variable.
func declared(c compiled, symbol string) (apart.Var, error) {
	var g *layout.Global
	for n, v := range c.globals {
		if c.file.Current(n) == symbol {
			g = &v
		}
	}
	switch d := c.file.Defs[symbol]; {
	case g == nil:
		return apart.Var{}, errors.New("its declaration can't be found")
	case g.Refer:
		return apart.Var{}, errors.New("it is a reference")
	case !g.Class && d != nil && d.Weak:
		return apart.Var{}, errors.New("it is in more than one file")
	}
	return apart.Var{Name: g.Name, File: g.File, Line: g.Line, Class: g.Class}, nil
}
