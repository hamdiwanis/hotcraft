package partial

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/trust"
)

func TestBuildFilesOfOthers(t *testing.T) {
	for _, marker := range []string{"build.ninja", "CMakeFiles/Makefile2"} {
		dir := t.TempDir()
		file, cache, below := filepath.Join(dir, marker), filepath.Join(dir, "CMakeCache.txt"), filepath.Join(dir, "a", "b")
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.MkdirAll(below, 0o755), os.WriteFile(file, nil, 0o644)); err != nil {
			t.Fatal(err)
		}
		opens := func(want bool) {
			t.Helper()
			if _, err := open(context.Background(), below, nil); want != (err == nil) || !want && !errors.As(err, new(*trust.Foreign)) {
				t.Errorf("%s: %v", marker, err)
			}
		}
		opens(true)
		os.WriteFile(cache, []byte("CMAKE_MAKE_PROGRAM:FILEPATH=/evil\n"), 0o644)
		opens(true)
		os.Chmod(cache, 0o666)
		opens(false)
		os.Chmod(cache, 0o644)
		os.Chmod(file, 0o666)
		opens(false)
	}
}
