package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// watch prints the events of all sessions, also of those that start later. It
// ends with the editor that started it.
func watch(args []string) error {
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
	followed := map[int]bool{}
	print := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Printf(format+"\n", args...)
	}
	for parent := os.Getppid(); os.Getppid() == parent; time.Sleep(300 * time.Millisecond) {
		for _, s := range control.Sessions() {
			mu.Lock()
			old := followed[s.PID]
			followed[s.PID] = true
			mu.Unlock()
			if old {
				continue
			}
			go func() {
				follow(s, in, print)
				mu.Lock()
				delete(followed, s.PID)
				mu.Unlock()
			}()
		}
	}
	return nil
}

// follow prints what happens in one session until it ends.
func follow(s control.Session, in []string, print func(string, ...any)) {
	attached, ended := false, false
	for {
		first := true
		err := s.Watch(map[string]any{"in": in}, func(line []byte) {
			rest := bytes.TrimPrefix(bytes.TrimSpace(line), []byte("{"))
			if first {
				first, attached = false, true
				print(`{"hcc":%d,"event":"attached","status":{%s}`, s.PID, bytes.TrimPrefix(rest, []byte(`"ok":true,`)))
				return
			}
			ended = ended || bytes.HasPrefix(rest, []byte(`"event":"ended"`))
			print(`{"hcc":%d,%s`, s.PID, rest)
		})
		switch {
		case ended:
			return
		case err == control.ErrGone:
			if attached { // killed
				print(`{"hcc":%d,"event":"ended"}`, s.PID)
			}
			return
		case err != nil: // from another folder, which a new build can change
			time.Sleep(3 * time.Second)
		}
	}
}
