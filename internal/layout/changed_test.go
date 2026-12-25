package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func types(t *testing.T, src string) Types {
	t.Helper()
	dir := t.TempDir()
	c, o := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
	if err := os.WriteFile(c, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if out, err := exec.Command(cxx, "-g", "-c", c, "-o", o).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, err := Read(o)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIncomplete(t *testing.T) {
	const app = "struct App { Engine *engine; const Engine *next; int n; }; App app;\n"
	some, all := types(t, "struct Engine;\n"+app), types(t, "struct Engine { int power; };\n"+app)
	if c := append(Changed(some, all), Changed(all, some)...); len(c) > 0 {
		t.Errorf("a type that is known now changed %q", c)
	}
	const engine = "Engine engine;\n"
	one, two := types(t, "struct Engine { int power; };\n"+app+engine), types(t, "struct Engine { int power, speed; };\n"+app+engine)
	if c := Changed(one, two); !slices.Contains(c, "Engine") {
		t.Errorf("a new field changed %q", c)
	}
	other := types(t, "enum Engine : char { A }; struct App { Engine engine; int n; }; App app;\n")
	wider := types(t, "enum Engine : short { A }; struct App { Engine engine; int n; }; App app;\n")
	if c := Changed(other, wider); !slices.Contains(c, "App") {
		t.Errorf("a wider field changed %q", c)
	}
}
