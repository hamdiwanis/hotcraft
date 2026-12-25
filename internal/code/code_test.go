package code

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// compile returns the functions of testdata/args.cpp by name.
func compile(t *testing.T, args ...string) map[string][]byte {
	t.Helper()
	o := filepath.Join(t.TempDir(), "args.o")
	args = append(args, "-O0", "-ffunction-sections", "-w", "-c", "testdata/args.cpp", "-o", o)
	if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	f, err := obj.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, a := range f.Atoms {
		if a.Kind == obj.Text {
			out[strings.TrimPrefix(a.Name(), "_")] = a.Data
		}
	}
	return out
}

func TestRead(t *testing.T) {
	type want struct {
		amd64, arm64 []int // the registers with arguments
		lost         bool
	}
	wants := map[string]want{
		"plain":    {[]int{1, 2, 6, 7, 8, 9}, []int{0, 1, 2, 3, 4, 5}, false},
		"stacked":  {[]int{1, 2, 6, 7, 8, 9}, []int{0, 1, 2, 3, 4, 5, 6, 7}, false},
		"floats":   {[]int{7, Vec, Vec + 1, Vec + 2}, []int{0, Vec, Vec + 1, Vec + 2, Vec + 3}, false},
		"whole":    {nil, nil, false},
		"lend":     {nil, nil, true},
		"pair":     {[]int{7, Vec}, []int{0, 1}, false},
		"store":    {[]int{6, 7}, []int{0, 1}, false},
		"changed":  {[]int{7}, []int{0}, true},
		"passed":   {[]int{7}, []int{0}, true},
		"element":  {[]int{2, 6, 7}, []int{0, 1, 2}, true},
		"method":   {[]int{Vec}, []int{Vec, Vec + 1}, true},
		"none":     {nil, nil, false},
		"large":    {[]int{7}, []int{0}, false},
		"array":    {[]int{7}, []int{0}, false},
		"early":    {[]int{7}, []int{0}, false},
		"variadic": {nil, nil, true},
	}
	type compiler struct {
		arch string
		args []string
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	all := []compiler{{runtime.GOARCH, []string{cxx}}}
	if _, err := exec.LookPath("clang++"); err == nil {
		all = append(all, compiler{"arm64", []string{"clang++", "--target=arm64-apple-macos11"}}, compiler{"amd64", []string{"clang++", "--target=x86_64-linux-gnu"}})
	}
	for _, c := range all {
		t.Run(fmt.Sprint(c.args), func(t *testing.T) {
			fns := compile(t, c.args...)
			for name, w := range wants {
				f, err := Read(c.arch, fns[name], nil)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if f.Lost() != w.lost {
					t.Errorf("%s: lost %v, want %v: %+v", name, f.Lost(), w.lost, f)
				}
				regs := w.amd64
				if c.arch == "arm64" {
					regs = w.arm64
				}
				if got := slices.Sorted(maps.Keys(f.Used)); regs != nil && !slices.Equal(got, regs) {
					t.Errorf("%s: arguments in %v, want %v", name, got, regs)
				}
				if name != "store" && name != "variadic" && f.Writes && c.arch == "amd64" {
					t.Errorf("%s writes elsewhere", name)
				}
			}
			read := func(name string) *Func {
				f, err := Read(c.arch, fns[name], nil)
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			if c.arch == "amd64" && !read("spoil").Lost() {
				t.Error("spoil changes its argument")
			}
			if !read("store").Writes {
				t.Error("store writes nothing")
			}
			if f := read("stacked"); f.Stack != 28 && f.Stack != 8 {
				t.Errorf("stacked reads %d bytes from the stack", f.Stack)
			}
			if read("stacked").Fits(read("plain")) || read("store").Fits(read("array")) || !read("array").Fits(read("early")) || read("floats").Fits(read("early")) {
				t.Error("wrong about which arguments are enough")
			}
			if read("large").End == 0 || read("large").End >= uint64(len(fns["large"])) {
				t.Errorf("large saves its arguments before %d", read("large").End)
			}
		})
	}
}

func TestUnusual(t *testing.T) {
	for _, c := range []struct {
		arch string
		code string
	}{
		{"amd64", "\x55\x48\x89\xe5\xe8\x00\x00\x00\x00\x89\x7d\xfc\xc3"}, // calls something, then saves edi
		{"amd64", "\x55\x48"}, // cut off
		{"arm64", "\x00\x00\x00\x94\xe0\x0f\x00\xb9\xe2\x0b\x00\xb9\xc0\x03\x5f\xd6"}, // the same
	} {
		if f, err := Read(c.arch, []byte(c.code), nil); err == nil {
			t.Errorf("read % x: %+v", c.code, f)
		}
	}
}

func TestThrough(t *testing.T) {
	at, pointer, ok := Called("amd64", []byte("\x90\x90\x90\xe8\x10\x00\x00\x00"), 0x1000)
	if at != 0x1010 || pointer || !ok {
		t.Errorf("a call goes to %#x, %v, %v", at, pointer, ok)
	}
	if at, pointer, ok = Called("amd64", []byte("\x90\x90\xff\x15\xf0\xff\xff\xff"), 0x1000); at != 0xff0 || !pointer || !ok {
		t.Errorf("a call goes through %#x, %v, %v", at, pointer, ok)
	}
	if _, _, ok = Called("amd64", []byte("\x90\x90\x90\x90\x90\x90\xff\xd0"), 0x1000); ok {
		t.Error("nobody knows where a call through a register goes")
	}
	if at, _, ok = Called("arm64", []byte("\x00\x00\x00\x00\xff\xff\xff\x97"), 0x1000); at != 0xff8 || !ok {
		t.Errorf("a call goes to %#x, %v", at, ok)
	}
	stub := "\xf3\x0f\x1e\xfa\xff\x25\x76\x2f\x00\x00\x66\x0f\x1f\x44\x00\x00"
	if at, ok := Through("amd64", []byte(stub), 0x1050); at != 0x3fd0 || !ok {
		t.Errorf("a stub goes through %#x, %v", at, ok)
	}
	stub = "\x10\x01\x00\xb0\x11\x46\x40\xf9\x10\x22\x02\x91\x20\x02\x1f\xd6"
	if at, ok := Through("arm64", []byte(stub), 0x1050); at != 0x22088 || !ok {
		t.Errorf("a stub goes through %#x, %v", at, ok)
	}
}
