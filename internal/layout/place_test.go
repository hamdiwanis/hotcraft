package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	all := map[string][]string{runtime.GOARCH: {cxx}}
	if _, err := exec.LookPath("clang++"); err == nil {
		all["arm64"] = []string{"clang++", "--target=arm64-apple-macos11"}
	}
	for arch, args := range all {
		for _, version := range []string{"-gdwarf-4", "-gdwarf-5"} {
			t.Run(strings.Join(append(args, version), " "), func(t *testing.T) {
				o := filepath.Join(t.TempDir(), "place.o")
				args := append(args[:len(args):len(args)], version, "-O0", "-ffunction-sections", "-w", "-c", "testdata/place.cpp", "-o", o)
				if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
				b, err := os.ReadFile(o)
				if err != nil {
					t.Fatal(err)
				}
				d, at, err := Debug(b)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range []struct {
					symbol  string
					line    int
					returns Returns
					copies  bool
				}{
					{"_ZN5space7nothingEi5Point", 14, Nothing, false},
					{"_ZN5space7pointerE4Rect", 17, Scalar, false},
					{"_ZN5Shape4moveEi", 19, Nothing, false},
					{"_ZN5Shape5whereEi", 22, Object, false},
					{"scalar", 23, Scalar, false},
					{"_ZL5local5Plain", 24, Nothing, arch == "arm64"},
					{"_Z5owneri5Owner", 25, Nothing, true},
					{"_Z6holder6Holder", 26, Nothing, true},
					{"_Z5twiceIiET_S0_", 27, Scalar, false},
					{"_ZNK5Point3lenEv", 5, Scalar, false},
					{"_ZZ5makesiEN5Local3getEi", 29, Scalar, false},
					{"_ZZ6lambdaiENKUliE_clEi", 30, Scalar, false},
					{"_Z6lambdai", 30, Scalar, false},
				} {
					symbol := c.symbol
					if _, ok := at[symbol]; !ok { // macOS
						symbol = "_" + symbol
					}
					pc, ok := at[symbol]
					p, there := Find(d, arch, pc)
					if !ok || !there {
						t.Errorf("%s isn't there", symbol)
						continue
					}
					if filepath.Base(p.File) != "place.cpp" || p.Line != c.line || p.Returns != c.returns || p.Copies != c.copies {
						t.Errorf("%s: %+v, want %+v", symbol, p, c)
					}
				}
				if p, ok := Find(d, arch, 1<<40); ok {
					t.Errorf("found what isn't there: %+v", p)
				}
			})
		}
	}
}
