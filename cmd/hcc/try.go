package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/try"
)

const tryUsage = `hcc try fetches a well-known program, builds it and starts it, ready to edit.

  hcc try NAME [-dir DIR] [-log FILE] [-v]

  -dir DIR   where to put it (default: a folder with its name, right here).
             The next time, hcc goes on with what is there

NAME is one of these:

`

func listPrograms() {
	fmt.Print(tryUsage)
	for _, p := range try.Programs {
		fmt.Printf("  %-9s  %s\n", p.Name, p.About)
	}
}

func prepareTry(args []string) (*runner, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		listPrograms()
		os.Exit(0)
	}
	var p *try.Program
	for _, known := range try.Programs {
		if known.Name == args[0] {
			p = known
		}
	}
	if p == nil {
		return nil, fmt.Errorf("hcc doesn't know a program %q; hcc try lists those it does", args[0])
	}
	fs := flag.NewFlagSet("try", flag.ExitOnError)
	fs.Usage = listPrograms
	dir := fs.String("dir", p.Name, "")
	log := fs.String("log", "", "")
	verbose := fs.Bool("v", false, "")
	fs.Parse(args[1:])
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("hcc try %s takes no %q", p.Name, fs.Arg(0))
	}
	logTo(*log)
	note := func(format string, args ...any) { say("›", format, args...) }
	r, err := p.Get(*dir, note)
	if err != nil {
		return nil, err
	}
	return &runner{db: r.DB, command: r.Build, verbose: *verbose, args: r.Args, ready: func() {
		time.AfterFunc(3*time.Second, func() { // after what the program prints first
			if edits := p.Suggest(*dir); edits != "" {
				say("›", "change it while it runs, and save. For example:%s", edits)
			}
		})
	}}, nil
}
