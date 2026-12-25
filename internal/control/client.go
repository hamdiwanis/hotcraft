package control

import (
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
	c, err := net.Dial("unix", s.path)
	if err != nil {
		return ErrGone
	}
	defer c.Close()
	if wait > 0 {
		c.SetDeadline(time.Now().Add(wait))
	}
	q := map[string]any{}
	maps.Copy(q, args)
	q["cmd"] = cmd
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return ErrGone
	}
	var line json.RawMessage
	var ne net.Error
	if err := json.NewDecoder(c).Decode(&line); errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("hcc (pid %d) didn't answer within %v; it may be busy with a compile", s.PID, wait)
	} else if err != nil {
		return ErrGone
	}
	var head struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return err
	}
	if !head.OK {
		return errors.New(head.Error)
	}
	if reply == nil {
		return nil
	}
	return json.Unmarshal(line, reply)
}
