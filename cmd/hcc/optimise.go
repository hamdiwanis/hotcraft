package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

func askDeoptimize(args []string) error { return askAboutFile("deoptimize", args) }
func askOptimize(args []string) error   { return askAboutFile("optimize", args) }

func askAboutFile(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	pid := fs.Int("pid", 0, "")
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	file := fs.Arg(0)
	if _, err := os.Stat(file); err == nil {
		if file, err = filepath.Abs(file); err != nil {
			return err
		}
	}
	s, err := choose(*pid)
	if err != nil {
		return err
	}
	var e control.Event
	if err := s.Call(cmd, map[string]any{"file": file}, &e, 0); err != nil {
		return err
	}
	fmt.Println(printable(e.Message))
	return nil
}

// optimise turns optimisation off or on for one file of the running program.
func (r *runner) optimise(q control.Request) (any, error) {
	var args struct{ File string }
	if err := q.Args(&args); err != nil || args.File == "" {
		return nil, errors.New("which file?")
	}
	switch {
	case r.building:
		return nil, errors.New("a build is under way, and the program restarts after it")
	case !r.alive:
		return nil, errors.New("the program isn't running")
	}
	t, do := time.Now(), r.s.Deoptimize
	if q.Cmd == "optimize" {
		do = r.s.Optimize
	}
	var res *session.Result
	err := session.ErrStale
	for i := 0; errors.Is(err, session.ErrStale) && i < 4; i++ {
		err = r.during(stamps(r.s.Files()), func(ctx context.Context) (err error) {
			res, err = do(ctx, args.File)
			return err
		})
	}
	if errors.Is(err, errStopped) {
		return nil, errors.New("the program ends or restarts first")
	}
	name := filepath.Base(args.File)
	var re *link.Restart
	if errors.As(err, &re) {
		err = fmt.Errorf("%s stays as it is:\n%s", name, strings.Join(re.Reasons, "\n"))
	}
	if errors.As(err, new(*session.Debugger)) {
		err = fmt.Errorf("%s stays as it is: %w", name, err)
	}
	if err != nil {
		return nil, err
	}
	took := time.Since(t)
	e := control.Event{Event: "optimized", Functions: res.Patched, Unsure: unsure(res), Duration: milliseconds(took)}
	text := fmt.Sprintf("%s has its usual optimisation again · %dms", name, took.Milliseconds())
	if q.Cmd == "deoptimize" {
		e.Event = "deoptimized"
		text = fmt.Sprintf("%s runs without optimisation · %dms\nCopies of its functions inside of other files stay optimised", name, took.Milliseconds())
		if len(res.Stay) > 0 {
			text += "\nThese stay optimised too, since a jump to other code doesn't fit into them: " + list(res.Stay, r.verbose)
		}
	}
	if e.Unsure != "" {
		text += "\n" + e.Unsure
	}
	r.tell(e, "✓", "%s", strings.Join(append([]string{text}, res.Notes...), "\n"))
	r.fills(res)
	r.wait(r.s.Describe)
	return r.latest, nil
}
