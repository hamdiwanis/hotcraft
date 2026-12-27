package compdb

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/trust"
)

func TestDatabaseOfOthers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compile_commands.json")
	if err := os.WriteFile(path, []byte(`[{"directory":"/","file":"a.c","command":"cc -c a.c"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if all, err := Load(dir, nil); err != nil || len(all) != 1 {
		t.Errorf("%v %v", all, err)
	}
	os.Chmod(path, 0o666)
	if all, err := Load(dir, nil); !errors.As(err, new(*trust.Foreign)) {
		t.Errorf("read what everybody can write to: %v %v", all, err)
	}
}
