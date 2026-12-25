package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFileIsNoLibrary maps the file of a patch. The program sees it among the
// loaded modules, but to hotcraft it isn't a library that was loaded.
func TestFileIsNoLibrary(t *testing.T) {
	c := connect(t, "#include <unistd.h>\nint main() { char c; return read(0, &c, 1); }\n")
	before, err := c.Images()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "patch")
	if err := os.WriteFile(path, make([]byte, 2*c.Page), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.File(c.FirstPool, c.Page, c.Page, path); err != nil {
		t.Fatal(err)
	}
	after, err := c.Images()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("%d libraries, then %d: %+v", len(before), len(after), after)
	}
}
