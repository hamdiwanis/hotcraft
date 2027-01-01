// Package control lets other terminals and editors talk to a running hcc,
// through a Unix socket in its session folder. Only its user can enter that
// folder. Both sides send one JSON object per line.
package control

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	backlog  = 256 // events that a watcher may be behind
	patience = 5 * time.Second
	parting  = 500 * time.Millisecond
)

// Request is a command with its arguments.
type Request struct {
	Cmd  string `json:"cmd"`
	line []byte
}

// Args decodes the other fields of the request.
func (q Request) Args(v any) error { return json.Unmarshal(q.line, v) }

// Version changes if an event or a field is removed or means something else.
const Version = 1

// Event tells watchers what happened. docs/protocol.md describes the kinds and
// their fields.
type Event struct {
	Version   int      `json:"version"`
	Time      string   `json:"time"`
	Event     string   `json:"event"`
	Program   string   `json:"program,omitempty"` // its name, if hcc runs several
	Mark      string   `json:"mark,omitempty"`
	Message   string   `json:"message,omitempty"` // as in the terminal
	Files     []string `json:"files,omitempty"`
	Functions []string `json:"functions,omitzero"`
	Moved     []string `json:"moved,omitempty"` // functions whose running loop went on in the new code
	Added     []string `json:"added,omitempty"`
	Set       []string `json:"set,omitempty"`  // variables that have their new initial value
	Kept      []string `json:"kept,omitempty"` // variables whose new initial value waits for a restart
	Unsure    string   `json:"unsure,omitempty"`
	Reasons   []string `json:"reasons,omitempty"`
	Diagnostics
	Duration float64 `json:"duration_ms,omitempty"`
	PID      int     `json:"pid,omitempty"`
	Signal   string  `json:"signal,omitempty"`
	Code     *int    `json:"code,omitempty"` // exit status of hcc

	Ran  []Function `json:"ran,omitempty"`
	Idle int        `json:"idle,omitempty"` // functions left out of Ran because they run all the time
}

// Stamp fills in the version and the time, unless they are there.
func (e Event) Stamp() Event {
	if e.Version == 0 {
		e.Version, e.Time = Version, time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return e
}

// Status is the reply to "status" and to "watch".
type Status struct {
	Version  int        `json:"version"`
	HCC      int        `json:"hcc"`            // its process id
	PID      int        `json:"pid,omitempty"`  // the program's, while it runs
	Name     string     `json:"name,omitempty"` // if hcc runs several programs
	Program  string     `json:"program"`
	Args     []string   `json:"args,omitempty"`
	Build    string     `json:"build,omitempty"`
	Attached bool       `json:"attached,omitempty"` // hcc didn't start the program
	State    string     `json:"state"`              // running, stopped, crashed, starting, building, or waiting for a save
	Files    int        `json:"files"`
	Paused   bool       `json:"paused,omitempty"`
	Changed  []string   `json:"changed,omitempty"` // files that wait, while it is paused
	Patched  []Function `json:"patched,omitempty"` // since the program started
	Memory   []Memory   `json:"memory,omitempty"`  // of the program while it runs, and of each library that was patched
	Diagnostics
	Deoptimized []string `json:"deoptimized,omitempty"` // sources that run without optimisation for now
	Last        *Event   `json:"last,omitempty"`
}

// Function is one of the program's own, and where its source is, if that is
// known.
type Function struct {
	Name  string `json:"name"`
	File  string `json:"file,omitempty"`
	Line  int    `json:"line,omitempty"`
	Count uint64 `json:"count,omitempty"`   // of calls, in "ran"
	Unrun bool   `json:"not_run,omitempty"` // patched, and not called since
}

// Memory is what patches use of the program's memory, in bytes. When a part of
// it is full, hcc takes more if some is free nearby.
type Memory struct {
	In       string `json:"in"` // the program, a library, or "closed libraries"
	Code     uint64 `json:"code"`
	CodeSize uint64 `json:"code_size"`
	Data     uint64 `json:"data"`
	DataSize uint64 `json:"data_size"`
}

// Call is a request that waits for its answer.
type Call struct {
	Request
	server *Server
	answer chan []byte
	feed   chan []byte
}

// Answer sends the reply. If a "watch" succeeds, all later events follow it.
func (c *Call) Answer(v any, err error) {
	if c.Cmd == "watch" && err == nil {
		c.feed = c.server.subscribe()
	}
	c.answer <- reply(v, err)
}

func reply(v any, err error) []byte {
	ok := err == nil
	if !ok {
		v = map[string]string{"error": err.Error()}
	}
	b, _ := json.Marshal(v)
	head := fmt.Sprintf(`{"ok":%t`, ok)
	if len(b) < 3 || b[0] != '{' {
		return []byte(head + "}\n")
	}
	return append([]byte(head+","), append(b[1:], '\n')...)
}

// Server is the side of the running hcc. A nil Server does nothing.
type Server struct {
	calls chan *Call
	asks  chan *Call
	l     net.Listener
	done  chan struct{}
	wg    sync.WaitGroup

	mu     sync.Mutex
	name   string // of the program, if hcc runs several
	closed bool
	conns  map[net.Conn]bool
	feeds  map[chan []byte]bool
}

// Listen opens the socket in a session folder.
func Listen(dir string) (*Server, error) {
	l, err := open(filepath.Join(dir, "control"))
	if err != nil {
		return nil, err
	}
	s := &Server{calls: make(chan *Call), asks: make(chan *Call), l: l, done: make(chan struct{}), conns: map[net.Conn]bool{}, feeds: map[chan []byte]bool{}}
	go s.accept()
	return s, nil
}

func open(path string) (net.Listener, error) {
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Again opens the socket again if it was deleted. If it can't, a later call may.
func (s *Server) Again() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.l.Addr().String()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return
	}
	s.l.Close() // first, because it deletes the file
	if l, err := open(path); err == nil {
		s.l = l
	}
}

// Call gives the program a name, and Name returns it.
func (s *Server) Call(name string) {
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.name = name
	}
}

func (s *Server) Name() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.name
}

// Calls has the requests, one at a time. Each one needs an Answer.
func (s *Server) Calls() <-chan *Call {
	if s == nil {
		return nil
	}
	return s.calls
}

// Asks is Calls for while hcc is busy: it has only "status" and "watch".
func (s *Server) Asks() <-chan *Call {
	if s == nil {
		return nil
	}
	return s.asks
}

// Emit sends an event to all watchers. It never waits for them: one that is
// too far behind is cut off.
func (s *Server) Emit(e Event) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e.Program = s.name
	b, _ := json.Marshal(e.Stamp())
	b = append(b, '\n')
	for f := range s.feeds {
		select {
		case f <- b:
		default:
			delete(s.feeds, f)
			close(f)
		}
	}
}

// Close ends all connections, after a moment for what was sent last.
func (s *Server) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.l.Close()
	s.closed = true
	close(s.done)
	for f := range s.feeds {
		delete(s.feeds, f)
		close(f)
	}
	for c := range s.conns {
		c.SetReadDeadline(time.Now())
		c.SetWriteDeadline(time.Now().Add(parting))
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Server) accept() {
	for {
		s.mu.Lock()
		l := s.l
		s.mu.Unlock()
		c, err := l.Accept()
		if err != nil {
			select {
			case <-s.done:
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		s.mu.Lock()
		if s.closed {
			c.Close()
		} else {
			s.conns[c] = true
			s.wg.Add(1)
			go s.serve(c)
		}
		s.mu.Unlock()
	}
}

func (s *Server) serve(c net.Conn) {
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		s.wg.Done()
	}()
	for in := bufio.NewScanner(c); in.Scan(); {
		q := &Call{server: s, answer: make(chan []byte, 1)}
		q.line = bytes.Clone(in.Bytes())
		if err := json.Unmarshal(q.line, &q.Request); err != nil {
			s.write(c, reply(nil, fmt.Errorf("a request is a JSON object on one line: %w", err)))
			return
		}
		asks := s.asks
		if q.Cmd != "status" && q.Cmd != "watch" {
			asks = nil
		}
		select {
		case s.calls <- q:
		case asks <- q:
		case <-s.done:
			return
		}
		var b []byte
		select {
		case b = <-q.answer:
		case <-s.done:
			select {
			case b = <-q.answer:
			default:
				return
			}
		}
		if s.write(c, b) != nil {
			s.unsubscribe(q.feed)
			return
		}
		if q.feed != nil {
			for b := range q.feed {
				if s.write(c, b) != nil {
					s.unsubscribe(q.feed)
					return
				}
			}
			return
		}
	}
}

func (s *Server) write(c net.Conn, b []byte) error {
	s.mu.Lock()
	if !s.closed {
		c.SetWriteDeadline(time.Now().Add(patience))
	}
	s.mu.Unlock()
	_, err := c.Write(b)
	return err
}

func (s *Server) subscribe() chan []byte {
	f := make(chan []byte, backlog)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feeds[f] = true
	return f
}

func (s *Server) unsubscribe(f chan []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.feeds, f)
}
