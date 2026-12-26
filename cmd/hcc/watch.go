package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// askWatch prints the events of all sessions, also of those that start later. It
// ends with the editor that started it.
func askWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.Parse(args)
	var in []string
	for _, d := range fs.Args() {
		p, err := filepath.Abs(d)
		if err != nil {
			return err
		}
		in = append(in, p)
	}
	var mu sync.Mutex
	followed := map[control.Session]bool{}
	print := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Println(printable(fmt.Sprintf(format, args...)))
	}
	for parent := os.Getppid(); os.Getppid() == parent; time.Sleep(300 * time.Millisecond) {
		for _, s := range control.Sessions() {
			mu.Lock()
			old := followed[s]
			followed[s] = true
			mu.Unlock()
			if old {
				continue
			}
			go func() {
				follow(s, in, print)
				mu.Lock()
				delete(followed, s)
				mu.Unlock()
			}()
		}
	}
	return nil
}

// follow prints what happens in one session until it ends.
func follow(s control.Session, in []string, print func(string, ...any)) {
	attached, exited, name := false, false, ""
	event := func(kind string) []byte {
		b, _ := json.Marshal(control.Event{Event: kind, Program: name}.Stamp())
		return bytes.Trim(b, "{}")
	}
	for {
		first := true
		err := s.Watch(context.Background(), map[string]any{"in": in}, func(line []byte) {
			rest := bytes.TrimPrefix(bytes.TrimSpace(line), []byte("{"))
			if first {
				var st control.Status
				json.Unmarshal(line, &st)
				first, attached, name = false, true, st.Name
				print(`{"hcc":%d,%s,"status":{%s}`, s.PID, event("attached"), bytes.TrimPrefix(rest, []byte(`"ok":true,`)))
				return
			}
			exited = exited || bytes.Contains(rest, []byte(`"event":"exited"`))
			print(`{"hcc":%d,%s`, s.PID, rest)
		})
		switch {
		case exited:
			return
		case err == control.ErrGone:
			if attached { // killed
				print(`{"hcc":%d,%s}`, s.PID, event("exited"))
			}
			return
		case err != nil: // from another folder, which a new build can change
			time.Sleep(3 * time.Second)
		}
	}
}
