package code

import (
	"encoding/binary"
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
	"github.com/hamdiwanis/hotcraft/internal/x86/against"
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
		"box":      {[]int{7, Vec, Vec + 1}, []int{0, Vec, Vec + 1, Vec + 2, Vec + 3}, false},
		"none":     {nil, nil, false},
		"large":    {[]int{7}, []int{0}, false},
		"array":    {[]int{7}, []int{0}, false},
		"early":    {[]int{7}, []int{0}, false},
		"variadic": {nil, nil, true},
		"convert":  {[]int{7, Vec, Vec + 1}, []int{0, Vec, Vec + 1}, false},
		"row":      {[]int{Vec, Vec + 1}, nil, true},
	}
	type compiler struct {
		arch string
		args []string
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	version, _ := exec.Command(cxx, "--version").Output()
	gcc := !strings.Contains(string(version), "clang")
	all := []compiler{{runtime.GOARCH, []string{cxx}}}
	levels := []string{"-march=x86-64", "-march=x86-64-v3", "-march=x86-64-v4"}
	if runtime.GOARCH == "amd64" {
		for _, l := range levels {
			all = append(all, compiler{"amd64", []string{cxx, l}})
		}
	}
	if _, err := exec.LookPath("clang++"); err == nil {
		all = append(all, compiler{"arm64", []string{"clang++", "--target=arm64-apple-macos11"}})
		for _, l := range levels {
			all = append(all, compiler{"amd64", []string{"clang++", "--target=x86_64-linux-gnu", l}})
		}
	}
	for _, c := range all {
		t.Run(fmt.Sprint(c.args), func(t *testing.T) {
			fns := compile(t, c.args...)
			elf := c.arch == "arm64" && len(c.args) == 1 && runtime.GOOS == "linux"
			for name, w := range wants {
				if fns[name] == nil && name == "row" {
					continue // it takes AVX
				}
				f, err := Read(c.arch, fns[name], nil)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				lost := w.lost
				if elf && gcc {
					lost = lost || name == "whole" || name == "lend" // only a register has the address of the object
				} else if elf {
					lost = (lost || name == "large") && name != "lend" // the frame has the address of the argument; an object looks like a pointer
				}
				if f.Lost() != lost {
					t.Errorf("%s: lost %v, want %v: %+v", name, f.Lost(), lost, f)
				}
				regs := w.amd64
				if c.arch == "arm64" {
					regs = w.arm64
				}
				if got := slices.Sorted(maps.Keys(f.Used)); regs != nil && !slices.Equal(got, regs) {
					t.Errorf("%s: arguments in %v, want %v", name, got, regs)
				}
				if name != "store" && name != "variadic" && name != "row" && f.Writes && c.arch == "amd64" {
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
			if !read("none").Aligned || !read("early").Aligned || read("plain").Aligned || read("store").Aligned {
				t.Error("wrong about what relies on the stack's alignment")
			}
			if !read("store").Writes {
				t.Error("store writes nothing")
			}
			stack := int64(28)
			if elf {
				stack = 12 // each has 8 bytes there, but on a Mac
			} else if c.arch == "arm64" {
				stack = 8
			}
			if f := read("stacked"); f.Stack != stack {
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
		{"amd64", "\x55\x48\x89\xe5\x85\xc0\x74\x07\xb9\x01\x00\x00\x00\xeb\x00\xe8\x00\x00\x00\x00\x89\x4d\xfc\xc3"}, // writes ecx only on one of two ways
		{"amd64", "\x55\x48\x89\xe5\x89\xf9\x74\x05\xe8\x00\x00\x00\x00\x89\x4d\xfc\xc3"},                             // keeps edi in ecx, calls something, then saves it
		{"arm64", "\x00\x00\x00\x94\xe0\x0f\x00\xb9\xe2\x0b\x00\xb9\xc0\x03\x5f\xd6"},                                 // the same
	} {
		if f, err := Read(c.arch, []byte(c.code), nil); err == nil {
			t.Errorf("read % x: %+v", c.code, f)
		}
	}
}

func TestLengths(t *testing.T) {
	against.Libc(t, func(b []byte) (int, bool) {
		in, err := x86(b)
		return in.size, err == nil
	})
}

func TestVectors(t *testing.T) {
	const start, end = "\x55\x48\x89\xe5", "\x5d\xc3"
	for _, c := range []struct {
		name, code  string
		used, stack int // bytes of xmm0 and of the stack, or -1 if it's refused
	}{
		{"vmovups %ymm0,-0x30(%rbp)", "\xc5\xfc\x11\x45\xd0", 32, 0},
		{"vzeroupper; vmovups %ymm0,-0x30(%rbp)", "\xc5\xf8\x77\xc5\xfc\x11\x45\xd0", 16, 0},
		{"vzeroall", "\xc5\xfc\x77", -1, 0},
		{"vaddps %ymm1,%ymm0,%ymm2", "\xc5\xfc\x58\xd1", 32, 0},
		{"vaddps %xmm1,%xmm0,%xmm2", "\xc5\xf8\x58\xd1", 16, 0},
		{"vmovss %xmm2,%xmm0,%xmm1", "\xc5\xfa\x10\xca", 16, 0},
		{"vcvtsi2sd %rax,%xmm0,%xmm1", "\xc4\xe1\xfb\x2a\xc8", 0, 0},
		{"vpxor %xmm0,%xmm0,%xmm0; vmovaps %xmm0,-0x10(%rbp)", "\xc5\xf9\xef\xc0\xc5\xf8\x29\x45\xf0", 0, 0},
		{"vpxor %xmm0,%xmm1,%xmm0", "\xc5\xf1\xef\xc0", 16, 0},
		{"vmovdqu64 0x40(%rbp),%zmm1", "\x62\xf1\xfe\x48\x6f\x4d\x01", 0, 112},
		{"vmovdqu8 %zmm0,-0x40(%rbp)", "\x62\xf1\x7f\x48\x7f\x45\xff", 32, 0},
		{"vmovss %xmm2,%xmm1,%xmm0{%k1}", "\x62\xf1\x76\x09\x10\xc2", -1, 0},
		{"vmovdqa64 %xmm16,%xmm1", "\x62\xb1\xfd\x08\x6f\xc8", -1, 0},
		{"vmovdqa64 %xmm1,%xmm16", "\x62\xe1\xfd\x08\x6f\xc1", -1, 0},
		{"vpcmpeqb %ymm1,%ymm0,%k0", "\x62\xf1\x7d\x28\x74\xc1", -1, 0},
	} {
		f, err := Read("amd64", []byte(start+c.code+end), nil)
		switch {
		case err != nil:
			if c.used >= 0 {
				t.Errorf("%s: %v", c.name, err)
			}
		case c.used < 0:
			t.Errorf("%s: %+v", c.name, f)
		case f.Used[Vec] != c.used || f.Stack != int64(c.stack):
			t.Errorf("%s: uses %d bytes of xmm0 and %d of the stack, want %d and %d", c.name, f.Used[Vec], f.Stack, c.used, c.stack)
		}
	}
}

func TestLoose(t *testing.T) {
	for _, c := range []struct {
		name, code string
		loose      bool
	}{
		{"aligned", "\x55\x48\x89\xe5\xe8\x00\x00\x00\x00\x5d\xc3", false},
		{"sub $0x8,%rsp", "\x55\x48\x89\xe5\x48\x83\xec\x08\xe8\x00\x00\x00\x00\xc9\xc3", true},
		{"sub $0x10,%rsp", "\x55\x48\x89\xe5\x48\x83\xec\x10\xe8\x00\x00\x00\x00\xc9\xc3", false},
		{"after a loop", "\x55\x48\x89\xe5\x48\x81\xec\x00\x10\x00\x00\x4c\x39\xdc\x75\xf4\x48\x83\xec\x08\xe8\x00\x00\x00\x00\xc9\xc3", true},
		{"no call", "\x55\x48\x89\xe5\x48\x83\xec\x08\xc9\xc3", false},
	} {
		if f, err := Read("amd64", []byte(c.code), nil); err != nil || f.Loose != c.loose {
			t.Errorf("%s: %+v, %v", c.name, f, err)
		}
	}
}

// gcc 15 keeps a part of the result in ecx while it checks the stack guard:
// the call doesn't return.
func TestGuard(t *testing.T) {
	code := "\x55\x48\x89\xe5\x89\x7d\xdc" + // mov %edi,-0x24(%rbp)
		"\x8b\x45\xe0\x89\xc1" + // mov -0x20(%rbp),%eax; mov %eax,%ecx
		"\x74\x05\xe8\x00\x00\x00\x00" + // je over the call
		"\x89\xc8\xc9\xc3" // mov %ecx,%eax
	f, err := Read("amd64", []byte(code), nil)
	if err != nil || f.Lost() || len(f.Used) != 1 || f.Used[7] != 4 {
		t.Errorf("%+v, %v", f, err)
	}
}

// gcc leaves the address of an object that was passed in a register that calls
// keep, and the code after the first call reads it from there.
func TestKept(t *testing.T) {
	code := []uint32{
		0xa9be7bfd, 0x910003fd, 0xf9000bf3, // stp x29, x30, [sp, #-32]!; mov x29, sp; str x19, [sp, #16]
		0xaa0003f3, 0x94000000, 0xf9400260, // mov x19, x0; bl; ldr x0, [x19]
		0xf9400bf3, 0xa8c27bfd, 0xd65f03c0, // ldr x19, [sp, #16]; ldp x29, x30, [sp], #32; ret
	}
	var b []byte
	for _, w := range code {
		b = le.AppendUint32(b, w)
	}
	if f, err := Read("arm64", b, nil); err != nil || f.Used[0] != 8 || !f.Lost() {
		t.Errorf("%+v, %v", f, err)
	}
}

func TestSystemRegisters(t *testing.T) {
	// mrs x0, tpidr_el0; ldr w0, [x0]; ret
	if f, err := Read("arm64", []byte("\x40\xd0\x3b\xd5\x00\x00\x40\xb9\xc0\x03\x5f\xd6"), nil); err != nil || len(f.Used) != 0 {
		t.Errorf("the thread pointer is read: %+v, %v", f, err)
	}
	// msr nzcv, x1; ret
	if f, err := Read("arm64", []byte("\x01\x42\x1b\xd5\xc0\x03\x5f\xd6"), nil); err != nil || f.Used[1] != 8 {
		t.Errorf("an argument goes to a system register: %+v, %v", f, err)
	}
}

func TestBits(t *testing.T) {
	// mulx %rdi,%rax,%rcx writes rcx, so what is saved isn't an argument.
	code := "\x55\x48\x89\xe5\xc4\xe2\xfb\xf6\xcf\x48\x89\x4d\xf8\x5d\xc3"
	f, err := Read("amd64", []byte(code), nil)
	if err != nil || len(f.Used) != 2 || f.Used[2] == 0 || f.Used[7] == 0 {
		t.Errorf("%+v, %v", f, err)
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

// Shifts by a constant are encoded like vectors of constants.
func TestVectorShifts(t *testing.T) {
	for w, reads := range map[uint32][]int{
		0x4f3f0420: {Vec + 1},      // sshr.4s v0, v1, #1
		0x6f3f0420: {Vec, Vec + 1}, // ushr.4s v0, v1, #1
		0x6f235420: {Vec, Vec + 1}, // sli.4s v0, v1, #3
		0x4f3f1420: {Vec, Vec + 1}, // ssra.4s v0, v1, #1
		0x4f3e8420: {Vec, Vec + 1}, // shrn2.4s v0, v1, #2
		0x4f000420: nil,            // movi.4s v0, #1
		0x6f000420: nil,            // mvni.4s v0, #1
	} {
		in, err := arm64(binary.LittleEndian.AppendUint32(nil, w))
		if err != nil {
			t.Errorf("%#x: %v", w, err)
			continue
		}
		slices.Sort(in.reads)
		if !slices.Equal(in.reads, reads) || !slices.Equal(in.writes, []int{Vec}) {
			t.Errorf("%#x reads %v and writes %v, want %v", w, in.reads, in.writes, reads)
		}
	}
}
