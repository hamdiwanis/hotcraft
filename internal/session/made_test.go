package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestNamesThatAreCounted(t *testing.T) {
	t.Parallel()
	const def = "#define CAT(a, b) a##b\n#define DEF(n) static int CAT(count, n);\n"
	for _, c := range []struct {
		name, header, text string
		want               bool
	}{
		{"no count", def, "DEF ( 1 )", false},
		{"another macro counts", def + "#define ID() __COUNTER__\n", "DEF ( 1 )", false},
		{"it counts", def, "DEF ( __COUNTER__ )", true},
		{"through others", def + "#define ID() \\\n\tNEXT\n # define NEXT __COUNTER__\n#define NEW() DEF(ID())\n", "NEW ( )", true},
		{"one of two definitions", "#define NEW() 1\n#undef NEW\n#define NEW() __COUNTER__\n", "NEW ( )", true},
		{"a circle", "#define A B\n#define B A\n// __COUNTER__\n", "A", false},
	} {
		dir := t.TempDir()
		source, header := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.h")
		for f, text := range map[string]string{source: "#include \"a.h\"\n" + c.text, header: c.header} {
			if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		line := obj.Made{Name: "hits_7", Text: "HIT ( )"}
		got := (&unit{}).counted([]obj.Made{line, {Name: "count1", Text: c.text, Counts: true}}, []string{header, source})
		if len(got) == 0 || got[0] != line || (len(got) == 2) != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
