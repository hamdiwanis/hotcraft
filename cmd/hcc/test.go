package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/partial"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

func prepareTest(args []string) (*runner, error) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	db := fs.String("p", "", "")
	target := fs.String("target", "", "")
	only := fs.Bool("n", false, "")
	manual := fs.Bool("manual", false, "")
	verbose := fs.Bool("v", false, "")
	log := fs.String("log", "", "")
	readFlags(fs, args)
	if fs.NArg() == 0 {
		mistake("which test? hcc test FILE")
	} else if fs.NArg() > 1 && fs.Arg(1) != "--" {
		mistake("%q is after the test: hcc's options come before it, and the test's own after --", fs.Arg(1))
	}
	src, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return nil, err
	}
	trust.Named(".") // the test runs anyway
	trust.Named(src)
	named := *db != ""
	if !named {
		if *db, err = database(src); err != nil {
			return nil, err
		}
	}
	if *db, err = filepath.Abs(*db); err != nil {
		return nil, err
	}
	if named {
		trust.Named(compdb.Path(*db))
	}
	logTo(*log)
	o := partial.Options{DB: *db, Source: src, Target: *target, All: *verbose, Say: func(text string) { say("·", "%s", text) }}
	began := time.Now()
	r := &runner{began: began, verbose: *verbose, ahead: true} // the next hcc test builds what has changed
	r.listen()
	if err := r.during(nil, func(ctx context.Context) error { return partial.Build(ctx, o) }); err != nil {
		return nil, distrust(err, folder(*db), 0)
	}
	dir, exe, err := o.Dir()
	if err != nil {
		return nil, err
	}
	if *only {
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := []string{self, "test", "-n", "-p", *db}
	if *target != "" {
		command = append(command, "-target", *target)
	}
	r.db, r.from, r.command = dir, folder(*db), compdb.Quote(append(command, src)...)
	r.args = append([]string{exe}, fs.Args()[min(2, fs.NArg()):]...)
	r.hold.on = *manual
	return r, nil
}

func database(src string) (string, error) {
	for d := filepath.Dir(src); ; d = filepath.Dir(d) {
		for _, p := range []string{d, filepath.Join(d, "build")} {
			if _, err := os.Stat(filepath.Join(p, "compile_commands.json")); err == nil {
				return p, nil
			}
		}
		if d == filepath.Dir(d) {
			return "", fmt.Errorf("no compile_commands.json above %s; name its folder with -p. CMake makes one with -DCMAKE_EXPORT_COMPILE_COMMANDS=ON", src)
		}
	}
}
