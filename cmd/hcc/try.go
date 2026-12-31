package main

import (
	"cmp"
	"context"
	"flag"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/try"
)

func prepareTry(args []string) (*runner, error) {
	fs := flag.NewFlagSet("try", flag.ContinueOnError)
	dir := fs.String("dir", "", "")
	log := fs.String("log", "", "")
	verbose := fs.Bool("v", false, "")
	if len(args) == 0 {
		args = []string{"-h"}
	}
	if strings.HasPrefix(args[0], "-") {
		readFlags(fs, args)
		mistake("which program? hcc try NAME, and then the options; hcc try lists the names")
	}
	i := slices.IndexFunc(try.Programs, func(p *try.Program) bool { return p.Name == args[0] })
	if i < 0 {
		mistake("hcc doesn't know a program %q; hcc try lists those it does", args[0])
	}
	p := try.Programs[i]
	onlyFlags(fs, args[1:])
	*dir = cmp.Or(*dir, p.Name)
	logTo(*log)
	note := func(format string, args ...any) { say("›", format, args...) }
	r := &runner{verbose: *verbose}
	r.listen()
	err := r.during(nil, func(ctx context.Context) error {
		got, err := p.Get(ctx, *dir, note)
		if err == nil {
			r.db, r.command, r.args = got.DB, got.Build, got.Args
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	r.ready = func() {
		time.AfterFunc(3*time.Second, func() { // after what the program prints first
			if edits := p.Suggest(*dir); edits != "" {
				say("›", "change it while it runs, and save. For example:%s", edits)
			}
		})
	}
	return r, nil
}
