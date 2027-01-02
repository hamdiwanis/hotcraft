package session

import (
	"cmp"
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/private"
)

// The session's folder can be deleted, and is a new one then.
func TestNewFolder(t *testing.T) {
	t.Parallel()
	dir, s, write := project(t)
	s.Until(t.Context())
	renew := func() {
		os.RemoveAll(s.tmp)
		os.Mkdir(s.tmp, 0o700)
	}
	u := s.units[0]
	b := newBasis()
	defer b.close()
	b.add(s.units)
	write("src/next.h", "#pragma once\ninline int next(int x) { return x + 2; }\n")
	for range 2 {
		renew()
		m, err := b.reflect(s.tmp, false)
		if err != nil {
			t.Fatal(err)
		}
		if missing(m.path(u.Source)) {
			t.Error("the replica isn't there")
		}
	}
	write("src/a.cpp", "#include <cstdio>\nint f(int x) { return x; }\n")
	s.startFaster(false)
	defer s.faster.wg.Wait()
	defer s.faster.stop()
	if done, why, err := s.precompile(u); !done || err != nil {
		t.Fatalf("not precompiled: %v, %s, %v", done, why, err)
	}
	if f, _ := s.usable(u); f == nil {
		t.Error("the precompiled headers aren't used")
	}
	renew()
	if f, _ := s.usable(u); f != nil {
		t.Error("the precompiled headers are gone, but not for hcc")
	}
	u.PCH = filepath.Join(dir, "inc/pre.h")
	for range 2 {
		renew()
		if _, err := s.compileWith(t.Context(), u, nil, "", ""); err != nil {
			t.Error(err)
		}
	}
}

// The compiler of this test deletes the session's folder the first time.
func TestFolderGoneMeanwhile(t *testing.T) {
	dir, s, write := project(t)
	var err error
	if s.tmp, err = private.Temporary(); err != nil {
		t.Fatal(err)
	}
	defer private.Remove(s.tmp)
	s.Until(t.Context())
	u, once := s.units[0], filepath.Join(dir, "once")
	write("cxx", "#!/bin/sh\ncase $* in *-c*) [ -e "+once+" ] || { : > "+once+"; rm -r "+s.tmp+"; } ;; esac\nexec "+cmp.Or(os.Getenv("CXX"), "c++")+" \"$@\"\n")
	u.Args[0] = filepath.Join(dir, "cxx")
	os.Chmod(u.Args[0], 0o755)

	if _, err := s.compileWith(t.Context(), u, nil, "", ""); err != nil {
		t.Error(err)
	}
	os.Remove(once)
	pre := *u
	pre.PCH = filepath.Join(dir, "inc/pre.h")
	if _, err := s.compileWith(t.Context(), &pre, nil, "", ""); err != nil {
		t.Errorf("precompiled headers: %v", err)
	}
	os.Remove(once)
	b := newBasis()
	defer b.close()
	b.add(s.units)
	write("src/next.h", "#pragma once\ninline int next(int x) { return x + 2; }\n")
	if _, err := s.compileFirst(t.Context(), b, u); err != nil {
		t.Errorf("a replica: %v", err)
	}

	os.Remove(once)
	write("src/a.cpp", "#include <cstdio>\nint f(int x) { return x; }\n")
	s.startFaster(false)
	defer s.faster.wg.Wait()
	defer s.faster.stop()
	if done, why, err := s.precompile(u); done || why == "" || err != nil {
		t.Errorf("without its folder: %v, %s, %v", done, why, err)
	}
	if done, why, err := s.precompile(u); !done || err != nil {
		t.Errorf("not precompiled: %v, %s, %v", done, why, err)
	}
}
