package obj

import (
	"maps"
	"slices"
	"testing"
)

const compoundSource = `
struct pin { const char *label; int *level; };
struct dev { const char *name; struct { int *total; } in; const struct pin *pins; };
const struct dev devs[2] = { { "a", { (int[1]){0} } }, { "b", { (int[1]){0} }, (const struct pin[]){ { "left", (int[1]){0} }, { "right", (int[1]){0} } } } };
int *lone = &(int[]){1, 2}[1];
static struct pin *const fixed = &(struct pin){"x"};
int use(void) { return fixed->label != 0; }
`

func checkCompound(t *testing.T, f *File) {
	t.Helper()
	var got []string
	for n := range f.Defs {
		if IsLiteral(n) {
			got = append(got, n)
		}
	}
	slices.Sort(got)
	want := []string{"*(*devs[1].pins)[0].level", "*(*devs[1].pins)[1].level", "*devs[0].in.total", "*devs[1].in.total", "*devs[1].pins", "*fixed", "*lone"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if rows := slices.Sorted(maps.Keys(f.Rows)); !slices.Equal(rows, []string{"(*devs[1].pins)", "devs"}) {
		t.Fatalf("rows of %q", rows)
	}
	for _, r := range f.Rows {
		if !r.Fixed || len(r.Rows) != 2 || !r.Rows[1][0].Text || !r.Rows[1][1].Memory {
			t.Errorf("rows are %+v", r)
		}
	}
}

func TestLiteralNames(t *testing.T) {
	f := compile(t, ".c", compoundSource, "-O0")
	f, err := Open(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	checkCompound(t, f)
}

func TestMachOLiteralNames(t *testing.T) {
	f := forMac(t, ".c", compoundSource, "-O0")
	f, err := Open(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	checkCompound(t, f)
}
