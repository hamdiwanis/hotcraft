package link

import (
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// After each save, all names of a place say what is live there, and a name that
// no file gives it any more doesn't.
func TestRename(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Mach-O has no aliases")
	}
	const (
		none   = "int probe() { return 1; }\n"
		calls  = "int f(int);\nint probe() { return f(1); }\nint f(int x) { return x * 3; }\n"
		class  = "struct S { int n; S(int); ~S(); };\nS::S(int x) : n(x * 3) {}\nS::~S() { n = 0; }\nint probe() { return S(1).n; }\n"
		inside = "struct S { int n; S(int x) : n(x * 3) {} ~S() { n = 0; } };\nint probe() { return S(1).n; }\n"
		both   = "extern \"C\" { int f() { return 3; } int g() __attribute__((alias(\"f\"))); }\nint probe() { return f() + g(); }\n"
		vars   = "extern \"C\" { int x = 3; extern int y __attribute__((alias(\"x\"))); }\nint probe() { return x + y; }\n"
	)
	with := func(s string, pairs ...string) string { return strings.NewReplacer(pairs...).Replace(s) }
	for name, saves := range map[string][]string{
		"static":         {none, calls, with(calls, "int f(", "static int f("), none, calls, with(calls, "* 3", "* 4"), calls},
		"constructor":    {none, class, with(class, "* 3", "* 4"), "namespace {\n" + with(class, "int probe", "}\nint probe"), class, inside, with(inside, "* 3", "* 4"), class, none, class},
		"from the start": {class, "namespace {\n" + with(class, "int probe", "}\nint probe", "* 3", "* 4"), class},
		"alias":          {none, both, with(both, "3", "4"), "extern \"C\" int f() { return 4; }\nint probe() { return f(); }\n", with(both, "3", "4"), none, both},
		"the other":      {both, with(both, "3", "4"), "extern \"C\" int g() { return 4; }\nint probe() { return g(); }\n", both},
		"variable":       {vars, with(vars, "x + y", "y"), "extern \"C\" int x = 3;\nint probe() { return x; }\n", vars, "extern \"C\" int y = 3;\nint probe() { return y; }\n", vars},
	} {
		t.Run(name, func(t *testing.T) {
			eachCompiler(t, func(t *testing.T, cxx string) {
				p := valued(map[string]*obj.File{"a.cpp": compileWith(t, cxx, saves[0]), "b.cpp": compileWith(t, cxx, "int other() { return 1; }\n")})
				for i, text := range saves[1:] {
					p.live(t, Change{Source: "a.cpp", New: compileWith(t, cxx, text)})
					f, at := p.Objects["a.cpp"], map[uint64]string{}
					for _, a := range f.Atoms {
						for _, n := range a.Names {
							k := p.table("a.cpp", n.Global)[n.Name]
							if a.Kind == obj.ROData || k == nil && n.Name != a.Name() {
								continue
							}
							if k == nil || k.FP != f.Fingerprint(a) || k.Addr != p.find("a.cpp", a).Addr {
								t.Errorf("save %d: %s is %+v", i+1, n.Name, k)
								continue
							}
							at[k.Addr] = n.Name
						}
					}
					for _, names := range []map[string]*Known{p.Globals, p.Locals["a.cpp"]} {
						for n, k := range names {
							if at[k.Addr] != "" && !defines(f, n) && k.FP != dropped {
								t.Errorf("save %d: %s is still %s", i+1, n, at[k.Addr])
							}
						}
					}
				}
			})
		})
	}
}
