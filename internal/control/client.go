package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Session is a running hcc.
type Session struct {
	PID  int
	path string
}

// ErrGone means that hcc ended, maybe long ago.
var ErrGone = errors.New("hcc ended")

// Sessions finds what this user runs.
func Sessions() []Session {
	paths, _ := filepath.Glob(filepath.Join(os.TempDir(), "hotcraft-*-*", "control"))
	var out []Session
	for _, p := range paths {
		s := Session{path: p}
		dir := filepath.Dir(p)
		if _, err := fmt.Sscanf(filepath.Base(dir), "hotcraft-%d-", &s.PID); err != nil || s.PID <= 0 {
			continue
		}
		if private(dir) && syscall.Kill(s.PID, 0) != syscall.ESRCH {
			out = append(out, s)
		}
	}
	return out
}

// private reports whether only this user can have put something in a folder.
func private(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

// Call sends a request and decodes its reply. It waits as long as it takes if
// wait is 0.
func (s Session) Call(cmd string, args map[string]any, reply any, wait time.Duration) error {
	c, _, line, err := s.ask(cmd, args, wait)
	if err != nil {
		return err
	}
	c.Close()
	if reply == nil {
		return nil
	}
	return json.Unmarshal(line, reply)
}

// Watch calls f with the reply to "watch", which is a Status, and then with
// each event, until the connection ends or ctx is over.
func (s Session) Watch(ctx context.Context, args map[string]any, f func(line []byte)) error {
	c, in, line, err := s.ask("watch", args, 0)
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	for err == nil {
		f(line)
		line, err = in.ReadBytes('\n')
	}
	return nil
}

func (s Session) ask(cmd string, args map[string]any, wait time.Duration) (c net.Conn, in *bufio.Reader, line []byte, err error) {
	if c, err = net.Dial("unix", s.path); err != nil {
		return nil, nil, nil, ErrGone
	}
	defer func() {
		if err != nil {
			c.Close()
		}
	}()
	if wait > 0 {
		c.SetDeadline(time.Now().Add(wait))
	}
	q := map[string]any{}
	maps.Copy(q, args)
	q["cmd"] = cmd
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return c, nil, nil, ErrGone
	}
	in = bufio.NewReader(c)
	line, err = in.ReadBytes('\n')
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return c, nil, nil, fmt.Errorf("hcc (pid %d) didn't answer within %v; it may be busy with a compile", s.PID, wait)
	} else if err != nil {
		return c, nil, nil, ErrGone
	}
	var head struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return c, nil, nil, err
	}
	if !head.OK {
		return c, nil, nil, errors.New(head.Error)
	}
	return c, in, line, nil
}
