package link

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// TestDescriptors checks how macOS code gets new thread-locals.
func TestDescriptors(t *testing.T) {
	p := linked(macOS(t, "int f() { return 1; }"))
	p.JumpSize = 4
	patch, err := p.Link([]Change{{Source: "a.cpp", New: macOS(t, `
struct D { D(int); ~D(); int v; };
static thread_local int n = 7;
static thread_local char z;
thread_local D d(3);
int f() { return n++ + d.v + z; }
`)}})
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := p.Lookup("")
	offsets := map[uint64]uint64{}
	for i := 0; i+24 <= len(patch.Data); i += 8 {
		if le.Uint64(patch.Data[i:]) == agent && le.Uint64(patch.Data[i+8:]) == 0 {
			offsets[le.Uint64(patch.Data[i+16:])]++
		}
	}
	if len(patch.ThreadLocals) != 4 { // and the guard of d
		t.Errorf("%d thread-locals: %+v", len(patch.ThreadLocals), patch.ThreadLocals)
	}
	seven := false
	for _, v := range patch.ThreadLocals {
		if offsets[v.Offset] != 1 {
			t.Errorf("no descriptor has %d: %v", v.Offset, offsets)
		}
		at := v.Addr - patch.DataAddr
		seven = seven || bytes.HasPrefix(patch.Data[at:], []byte{7, 0, 0, 0}) && v.Size >= 4
	}
	if !seven {
		t.Error("the initial value of n is missing")
	}
}

// TestNoThreadLocals is about systems where the agent has no function for new
// thread-locals.
func TestNoThreadLocals(t *testing.T) {
	const before = "thread_local int old;\nint f() { return old; }\n"
	p := linked(build(t, before))
	p.Lookup = func(name string) (uint64, error) {
		if strings.HasSuffix(name, "hotcraft_tls") {
			return 0, nil
		}
		return 0xffff000, nil
	}
	_, err := p.Link([]Change{{Source: "a.cpp", New: build(t, "static thread_local int fresh;\nthread_local int old;\nint f() { return old + ++fresh; }\n")}})
	if err == nil || !strings.Contains(err.Error(), "new thread-local variable: "+prefix()+"_ZL5fresh") {
		t.Errorf("want a refusal, got %v", err)
	}
}

// TestThreadLocalAccess checks that code asks the agent for new thread-locals,
// and only for those.
func TestThreadLocalAccess(t *testing.T) {
	const old = "static thread_local int old = 3;\nthread_local int known = 4;\nint f() { return old + known; }\n"
	const agent, loader = 0x20000000, 0x21000000
	eachCompiler(t, func(t *testing.T, cxx string) {
		if runtime.GOOS == "darwin" {
			t.Skip("macOS finds them in its own way")
		}
		arm := runtime.GOARCH == "arm64"
		for _, c := range []struct{ new, why string }{
			{"static thread_local int a = 1;\nthread_local int b = 2;\nint f() { return old + a + known + b; }", ""},
			{"__attribute__((tls_model(\"initial-exec\"))) thread_local int a = 1;\nint f() { return a++; }", "_Z1fv uses the new thread-local variable a in a way"},
			{"static thread_local int a = 1;\n__attribute__((optimize(\"O2\"))) int f() { return a++ + old; }", "merged"},
		} {
			p := linked(builtBy(t, cxx, old))
			p.Lookup = func(name string) (uint64, error) {
				if name == "hotcraft_tls" {
					return agent, nil
				}
				return loader, nil
			}
			f := builtBy(t, cxx, strings.Replace(old, "int f() { return old + known; }", c.new, 1))
			if c.why == "merged" {
				if !merged(f.Defs["_Z1fv"].Atom) {
					continue // clang has no such attribute
				}
				c.why = "in a way"
			}
			patch, err := p.Link([]Change{{Source: "a.cpp", New: f}})
			if c.why != "" {
				if err == nil || !strings.Contains(err.Error(), c.why) {
					t.Errorf("%s: %v, want %s", c.new, err, c.why)
				}
				continue
			} else if err != nil {
				t.Errorf("%s: %v", c.new, err)
				continue
			}
			calls := map[uint64]int{}
			for i := 0; arm && i+24 <= len(patch.Data); i += 8 {
				if d := patch.Data[i:]; le.Uint64(d) == agent { // a descriptor
					calls[map[uint64]uint64{0: loader, blockModule: agent}[le.Uint64(d[8:])]]++
				}
			}
			for i := range patch.Code[:len(patch.Code)-4] {
				if !arm && patch.Code[i] == 0xe8 {
					calls[patch.CodeAddr+uint64(i)+5+uint64(int64(int32(le.Uint32(patch.Code[i+1:]))))]++
				}
			}
			if len(patch.ThreadLocals) != 2 || calls[agent] != 2 || calls[loader] != 2 {
				t.Errorf("%d new thread-locals, %d calls of the agent, %d of the loader", len(patch.ThreadLocals), calls[agent], calls[loader])
			}
			p.Optimised = map[string]bool{"a.cpp": true}
			if _, err := p.Link([]Change{{Source: "a.cpp", New: f}}); err == nil || !strings.Contains(err.Error(), "new thread-local variable in an optimised file") {
				t.Errorf("in an optimised file: %v", err)
			}
			p.Optimised, p.Library = nil, true
			used := uint64(40)
			p.Blocks = &used // by another module
			if patch, err := p.Link([]Change{{Source: "a.cpp", New: f}}); err != nil {
				t.Errorf("in a library: %v", err)
			} else if patch.Spend(); len(patch.ThreadLocals) != 2 || patch.ThreadLocals[0].Offset != 40 || used != 48 {
				t.Errorf("in a library: %v, and %d bytes are used then", patch.ThreadLocals, used)
			}
			inline := builtBy(t, cxx, "inline thread_local int shared;\n"+strings.Replace(old, "return old", "return shared + old", 1))
			if _, err := p.Link([]Change{{Source: "a.cpp", New: inline}}); err == nil || !strings.Contains(err.Error(), "that several libraries may have: shared") {
				t.Errorf("an inline one in a library: %v", err)
			}
		}
	})
}

// TestExternThreadLocals uses thread-locals that are defined somewhere else.
func TestExternThreadLocals(t *testing.T) {
	const uses = "extern __thread int there;\nint f() { return there; }\n"
	user := build(t, uses)
	link := func(p *Program, more ...Change) (*Patch, error) {
		return p.Link(append(more, Change{Source: "a.cpp", New: user}))
	}
	p := linked(build(t, "int f() { return 1; }\n"))
	if patch, err := link(p); err == nil {
		t.Errorf("one from a library was linked: % x", patch.Data)
	} else if !strings.Contains(err.Error(), "the program has no thread-local variable "+prefix()+"there") {
		t.Error(err)
	}
	patch, err := link(p, Change{Source: "b.cpp", New: build(t, "__thread int there = 5;\n")})
	if err != nil {
		t.Fatal(err)
	}
	if len(patch.ThreadLocals) != 1 {
		t.Errorf("a new one from another file: %+v", patch.ThreadLocals)
	}
	p.Globals[prefix()+"there"] = &Known{Addr: ^uint64(0) - 15, Size: 4}
	if patch, err = link(p); err != nil {
		t.Fatal(err)
	}
	if len(patch.ThreadLocals) != 0 || !bytes.Contains(patch.Data, le.AppendUint64(nil, ^uint64(0)-15)) {
		t.Errorf("one that the program has: % x", patch.Data)
	}
}

func TestExternThreadLocalOnMacOS(t *testing.T) {
	p := linked(macOS(t, "int f() { return 1; }\n"))
	p.JumpSize = 4
	user := Change{Source: "a.cpp", New: macOS(t, "extern __thread int there;\nint f() { return there; }\n")}
	if _, err := p.Link([]Change{user}); err == nil || !strings.Contains(err.Error(), "the program has no thread-local variable _there") {
		t.Error(err)
	}
	patch, err := p.Link([]Change{user, {Source: "b.cpp", New: macOS(t, "__thread int there = 5;\n")}})
	if err != nil || len(patch.ThreadLocals) != 1 {
		t.Errorf("a new one from another file: %+v, %v", patch, err)
	} else if patch.Stays {
		t.Error("the program can't be unloaded")
	}
	p.Library = true
	if patch, err = p.Link([]Change{{Source: "a.cpp", New: macOS(t, "static __thread int own = 5;\nint f() { return own; }\n")}}); err != nil || !patch.Stays || len(patch.ThreadLocals) != 1 {
		t.Errorf("in a library: %+v, %v", patch, err)
	}
}

func TestExternThreadLocalOnArm64(t *testing.T) {
	build := func(src string) *obj.File { return builtFor(t, src, "aarch64-linux-gnu") }
	p := linked(build("int f() { return 1; }\n"))
	p.JumpSize = 4
	user := Change{Source: "a.cpp", New: build("extern __thread int there;\nint f() { return there; }\n")}
	if _, err := p.Link([]Change{user}); err == nil || !strings.Contains(err.Error(), "the program has no thread-local variable there") {
		t.Error(err)
	}
	p.Globals["there"] = &Known{Addr: 16, Size: 4}
	if _, err := p.Link([]Change{user}); err != nil {
		t.Error(err)
	}
}
