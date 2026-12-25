package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// The source is saved while the normal compile reads it, and undone after it.
func TestPrecompileUndone(t *testing.T) {
	dir := t.TempDir()
	source, compiler, once := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "compiler"), filepath.Join(dir, "once")
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	const text = "#include <cstddef>\nint f(int n) { return n + 1; }\n"
	write(source, text, 0o644)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	write(compiler, `#!/bin/sh
case " $* " in
*" `+source+` "*) if [ ! -e `+once+` ]; then
	: > `+once+`
	cp `+source+` `+once+`.cpp
	sed 's/n + 1/n + 2/' `+once+`.cpp > `+source+`
	`+cxx+` "$@"
	code=$?
	sleep 0.05
	cat `+once+`.cpp > `+source+`
	exit $code
fi ;;
esac
exec `+cxx+` "$@"
`, 0o755)

	u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{compiler, "-O0", "-c", source, "-o", "a.o"}}}
	s := &Session{tmp: dir, units: []*unit{u}}
	s.startFaster()
	defer s.faster.wg.Wait()
	defer s.faster.stop()
	if done, err := s.precompile(u); !done || err != nil {
		t.Fatalf("not precompiled: %v, %v", done, err)
	}
	if _, err := os.Stat(once); err != nil {
		t.Fatal("the source wasn't saved during the compile")
	}
	if p := s.faster.ready[u].pairs; len(p) > 0 {
		t.Errorf("another version of the source counts as the same: %v", p)
	}
}
