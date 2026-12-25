package link

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

var (
	folder  string
	objects sync.Map
)

func TestMain(m *testing.M) {
	var err error
	if folder, err = os.MkdirTemp("", "hotcraft-link-"); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(folder)
	os.Exit(code)
}

// compiled returns the path of a source's object, which tests share.
func compiled(name, src string, command ...string) (string, error) {
	once, _ := objects.LoadOrStore(fmt.Sprintf("%q", append(command, name, src)), sync.OnceValues(func() (string, error) {
		dir, err := os.MkdirTemp(folder, "")
		if err != nil {
			return "", err
		}
		in, out := filepath.Join(dir, name), filepath.Join(dir, "a.o")
		if err := os.WriteFile(in, []byte(src), 0o600); err != nil {
			return "", err
		}
		if b, err := exec.Command(command[0], slices.Concat(command[1:], []string{"-c", in, "-o", out})...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%q: %w\n%s\n%s", command, err, b, src)
		}
		return out, nil
	}))
	return once.(func() (string, error))()
}
