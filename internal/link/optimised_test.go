package link

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// fn is a function: what makes it differ, whom it calls, and whose address it
// takes.
type fn struct {
	body           string
	calls, takes   string
	global, folded bool
	result         bool // it returns something
}

func file(vars map[string]string, funcs map[string]fn) *obj.File {
	f := &obj.File{Defs: map[string]*obj.Sym{}, Vars: vars, Funcs: map[string]bool{}, Void: map[string]bool{}}
	for n, c := range funcs {
		code := []byte("\x48\x8d\x05\x00\x00\x00\x00" + strings.Repeat("\xe8\x00\x00\x00\x00", 4) + "\x90\x90\x90")
		if len(c.body) == 1 {
			code = append(code, 0x6a) // push it, so that this is code
		}
		code = append(code, c.body...)
		s := &obj.Sym{Name: n, Global: c.global}
		s.Atom = &obj.Atom{Kind: obj.Text, Data: code, Size: uint64(len(code)), Align: 1, Names: []*obj.Sym{s}}
		f.Defs[n], f.Funcs[n], f.Void[n] = s, true, !c.result
		f.Atoms = append(f.Atoms, s.Atom)
	}
	sym := func(n string) *obj.Sym {
		if s := f.Defs[n]; s != nil {
			return s
		}
		return &obj.Sym{Name: n, Global: true}
	}
	for n, c := range funcs {
		a := f.Defs[n].Atom
		for _, to := range strings.Fields(c.takes) {
			a.Relocs = append(a.Relocs, obj.Reloc{Off: 3, Kind: obj.PCRel32, Sym: sym(to), Add: -4})
		}
		for i, to := range strings.Fields(c.calls) {
			a.Relocs = append(a.Relocs, obj.Reloc{Off: uint64(8 + 5*i), Kind: obj.PCRel32, Sym: sym(to), Add: -4})
		}
	}
	slices.SortFunc(f.Atoms, func(a, b *obj.Atom) int { return strings.Compare(a.Name(), b.Name()) })
	return f
}

const source = "a.c"

// built is a program made from a file. Functions with folded share an address.
func built(f *obj.File, funcs map[string]fn) *Program {
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{source: {}}, Objects: map[string]*obj.File{},
		Partial: map[string]bool{source: true}, Optimised: map[string]bool{source: true}, Foreign: map[string]string{},
		Lookup: func(n string) (uint64, error) { return 0, errors.New("no " + n) },
		Page:   4096, Code: 0x500000, CodeEnd: 0x510000, DataAt: 0x510000, DataEnd: 0x520000, JumpSize: 5}
	var same []string
	for n, c := range funcs {
		if c.folded {
			same = append(same, n)
		}
	}
	for i, a := range f.Atoms {
		k := &Known{Addr: 0x400000 + uint64(i)*0x100, Size: a.Size}
		if n := a.Name(); funcs[n].folded {
			k.Addr, k.Shared = 0x409000, same
		}
		p.table(source, a.Names[0].Global)[a.Name()] = k
	}
	p.Baseline(source, f)
	return p
}

func live(p *Patch) {
	p.Spend()
	p.Commit()
}

func names(spans []Span) string {
	var out []string
	for _, s := range spans {
		out = append(out, s.Name)
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), " ")
}

type funcs = map[string]fn

func TestOptimised(t *testing.T) {
	for _, c := range []struct {
		name             string
		vars, now        map[string]string
		old, new         funcs
		reason, patched  string
		avoid            string
		foreign, regular bool
	}{
		{name: "nothing depends on it",
			old: funcs{"f": {body: "1", calls: "g"}, "g": {body: "1"}}, new: funcs{"f": {body: "1", calls: "g"}, "g": {body: "2"}},
			patched: "g"},
		{name: "a caller that changed too",
			old: funcs{"f": {body: "1", calls: "g"}, "g": {body: "1"}}, new: funcs{"f": {body: "2", calls: "g"}, "g": {body: "2"}},
			patched: "f g", avoid: "f"},
		{name: "a caller of a caller",
			old:     funcs{"f": {body: "1", calls: "h"}, "h": {body: "1", calls: "i"}, "i": {body: "1", calls: "j"}, "j": {body: "1", calls: "g"}, "g": {body: "1"}},
			new:     funcs{"f": {body: "2", calls: "h"}, "h": {body: "1", calls: "i"}, "i": {body: "1", calls: "j"}, "j": {body: "1", calls: "g"}, "g": {body: "2"}},
			patched: "f g", avoid: "f"},
		{name: "a recursive function",
			old: funcs{"f": {body: "1", calls: "f"}}, new: funcs{"f": {body: "2", calls: "f"}},
			patched: "f", avoid: "f"},
		{name: "a debug build",
			old: funcs{"f": {body: "1", calls: "g"}, "g": {body: "1"}}, new: funcs{"f": {body: "2", calls: "g"}, "g": {body: "2"}},
			patched: "f g", regular: true},
		{name: "main",
			old: funcs{"main": {body: "1", global: true}}, new: funcs{"main": {body: "2", global: true}},
			reason: "the change is also in main()"},
		{name: "a program that was built differently", foreign: true,
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}},
			reason: "it differs"},
		{name: "a pointer to a function that changed",
			old: funcs{"f": {body: "1", takes: "g"}, "g": {body: "1"}}, new: funcs{"f": {body: "1", takes: "g"}, "g": {body: "2"}},
			patched: "g"},
		{name: "a pointer that the new code doesn't take",
			old: funcs{"f": {body: "1", takes: "g"}, "g": {body: "1"}}, new: funcs{"f": {body: "2", calls: "g"}, "g": {body: "2"}},
			reason: "the program may still have a pointer to g"},
		{name: "a pointer to a function that is gone, which calls one that changed",
			old: funcs{"f": {body: "1", takes: "g"}, "g": {body: "1", calls: "h"}, "h": {body: "1"}}, new: funcs{"f": {body: "2"}, "h": {body: "2"}},
			reason: "the program may still call g, which the new code doesn't have"},
		{name: "a function that is gone and can't be called",
			old: funcs{"f": {body: "1", calls: "g"}, "g": {body: "1", calls: "h"}, "h": {body: "1"}}, new: funcs{"f": {body: "2", calls: "h"}, "h": {body: "2"}},
			patched: "f h", avoid: "f"},
		{name: "one of two functions with the same code",
			old: funcs{"f": {body: "1", global: true, folded: true}, "g": {body: "1", global: true, folded: true}},
			new: funcs{"f": {body: "2", global: true}, "g": {body: "1", global: true}}, reason: "f and g have the same code in the program"},
		{name: "both functions with the same code",
			old: funcs{"f": {body: "1", global: true, folded: true}, "g": {body: "1", global: true, folded: true}},
			new: funcs{"f": {body: "2", global: true}, "g": {body: "2", global: true}}, patched: "f"},
		{name: "a variable that the program doesn't have",
			vars: map[string]string{"n": obj.Gone}, now: map[string]string{"n": "at n"},
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}}, reason: "no copy of the variable n"},
		{name: "a variable that never changed",
			vars: map[string]string{"n": obj.Constant}, now: map[string]string{"n": "at n"},
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}}, patched: "f"},
		{name: "a variable in another form",
			vars: map[string]string{"n": "at n"}, now: map[string]string{"n": "at n 94 01"},
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}}, reason: "stores the variable n in another way"},
		{name: "a lambda before another",
			old:    funcs{"_ZNSt17_Function_handlerIFiiEZ1fvEUliE_E9_M_invokeEv": {body: "1"}},
			new:    funcs{"_ZNSt17_Function_handlerIFiiEZ1fvEUliE_E9_M_invokeEv": {body: "2"}, "_ZNSt17_Function_handlerIFiiEZ1fvEUliE0_E9_M_invokeEv": {body: "1"}},
			reason: "a lambda was added, removed or moved in _Z1fv"},
		{name: "two lambdas that changed places, with clang",
			old:    funcs{"_ZNSt17_Function_handlerIFiiEZ1fvE3$_0E9_M_invokeEv": {body: "1"}, "_ZNSt17_Function_handlerIFiiEZ1fvE3$_1E9_M_invokeEv": {body: "2"}},
			new:    funcs{"_ZNSt17_Function_handlerIFiiEZ1fvE3$_0E9_M_invokeEv": {body: "2"}, "_ZNSt17_Function_handlerIFiiEZ1fvE3$_1E9_M_invokeEv": {body: "1"}},
			reason: "a lambda was added, removed or moved in _Z1fv"},
		{name: "a lambda's body",
			old:     funcs{"_ZNSt17_Function_handlerIFiiEZ1fvEUliE_E9_M_invokeEv": {body: "1"}},
			new:     funcs{"_ZNSt17_Function_handlerIFiiEZ1fvEUliE_E9_M_invokeEv": {body: "2"}},
			patched: "_ZNSt17_Function_handlerIFiiEZ1fvEUliE_E9_M_invokeEv"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := built(file(c.vars, c.old), c.old)
			p.Optimised[source] = !c.regular
			if c.foreign {
				p.Foreign[source] = "it differs"
			}
			patch, err := p.Link([]Change{{Source: source, New: file(c.now, c.new)}})
			if c.reason != "" {
				if err == nil || !strings.Contains(err.Error(), c.reason) {
					t.Errorf("got %v, want %q", err, c.reason)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range patch.Redirects {
				got = append(got, r.Name)
			}
			slices.Sort(got)
			if s := strings.Join(got, " "); s != c.patched {
				t.Errorf("patched %q, want %q", s, c.patched)
			}
			if s := names(patch.Avoid); s != c.avoid {
				t.Errorf("%q must not run, want %q", s, c.avoid)
			}
		})
	}
}

// A function that was replaced twice may still run in all three versions.
func TestOldVersions(t *testing.T) {
	at := func(v string) funcs {
		return funcs{"f": {body: v, calls: "g"}, "g": {body: v}}
	}
	p := built(file(nil, at("1")), at("1"))
	first := *p.Locals[source]["f"]
	var last []Span
	for i, v := range []string{"2", "3", "4"} {
		patch, err := p.Link([]Change{{Source: source, New: file(nil, at(v))}})
		if err != nil {
			t.Fatal(err)
		}
		if len(patch.Avoid) != i+1 {
			t.Fatalf("save %d: %d versions must not run, want %d: %v", i+1, len(patch.Avoid), i+1, patch.Avoid)
		}
		if s := patch.Avoid[0]; s.From != first.Addr+1 || s.To != first.Addr+first.Size {
			t.Errorf("save %d: the program's own version is at %v, not %v", i+1, first.Addr, s)
		}
		if s := patch.Avoid[i]; last != nil && s != last[0] {
			t.Errorf("save %d: the last version is at %v, not %v", i+1, last, s)
		}
		live(patch)
		last = p.Locals[source]["f"].spans
	}
	if patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"f": {body: "5", calls: "g"}, "g": {body: "4"}})}}); err != nil || len(patch.Avoid) != 0 {
		t.Errorf("only a caller changed: %v, avoid %v", err, patch.Avoid)
	}
}

// A thread that goes back to the jump would call the new code with whatever is
// in the registers.
func TestLoopToTheJump(t *testing.T) {
	p := built(file(nil, funcs{"f": {body: "\xeb\xe0"}}), funcs{"f": {}})
	for i, body := range []string{"\xeb\xe0\x90", "\xeb\xe0\x91"} {
		patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"f": {body: body}})}})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(patch.Avoid); got != 1-i { // later, the jump isn't in the way
			t.Errorf("save %d: %d pieces must not run", i+1, got)
		}
		live(patch)
	}
}

func TestLeft(t *testing.T) {
	at := func(v string) funcs {
		return funcs{"f": {body: v, calls: "g", global: true}, "g": {body: v}}
	}
	p := built(file(nil, at("1")), at("1"))
	save := func(v string) *Patch {
		t.Helper()
		patch, err := p.Link([]Change{{Source: source, New: file(nil, at(v))}})
		if err != nil {
			t.Fatal(err)
		}
		live(patch)
		return patch
	}
	save("2")
	first := p.Old()
	save("3")
	p.Left(first[:1])
	if old := p.Old(); !slices.Equal(old, first[:1]) {
		t.Errorf("left with %v, want %v", old, first[:1])
	}
	if patch := save("4"); len(patch.Avoid) != 2 || !slices.Contains(patch.Avoid, first[0]) {
		t.Errorf("%v must not run, want the first version and the last", patch.Avoid)
	}
}

func TestEntry(t *testing.T) {
	const ret = "\xc3"
	for _, c := range []struct {
		name, code, after, part, why string
	}{
		{"long enough", "\xb8\x01\x00\x00\x00" + ret, "", "", ""},
		{"small, then nothing", "\x31\xc0" + ret, "", "", "too small"},
		{"small, then another function", "\x31\xc0" + ret, "\xb8\x01\x00\x00\x00", "", "too small"},
		{"small, then a long nop", "\x31\xc0" + ret, "\x66\x2e\x0f\x1f\x84\x00\x00\x00\x00\x00", "", ""},
		{"small, then breakpoints", ret, "\xcc\xcc\xcc\xcc", "", ""},
		{"small, then too little padding", ret, "\x90\x90\xc3\x90", "", "too small"},
		{"a loop to its start", "\xff\xcf\x90\x90\x90\x90\x75\xf8" + ret, "", "", ""},
		{"a loop to its second instruction", "\x31\xc0\xff\xcf\x90\x90\x90\x75\xf9" + ret, "", "", "starts with a loop"},
		{"a loop behind the jump", "\x90\x90\x90\x90\x90\xff\xcf\x75\xfc" + ret, "", "", ""},
		{"a call at once", "\xff\xd0\x90\x90\x90\x90" + ret, "", "", "starts with a call"},
		{"a part that goes back", "\x31\xc0\x90\x90\x90\x90" + ret, "", "\xe9\xfd\xfe\xff\xff", "starts with a loop"},
		{"push first", "\x55\x48\x89\xe5\x5d" + ret, "", "", ""},
		{"push first, and a part that goes back", "\xf3\x0f\x1e\xfa\x55\x48\x89\xe5\x5d" + ret, "", "\xe9\x04\xff\xff\xff", "starts with a loop"},
		{"push first, and a part that goes to its start", "\xf3\x0f\x1e\xfa\x55\x48\x89\xe5\x5d" + ret, "", "\xe9\xff\xfe\xff\xff", ""},
		{"not code", "\x06\x06\x06\x06\x06\x06", "", "", "can't be read"},
	} {
		mem := []byte(c.code + c.after)
		if c.part != "" {
			mem = append(mem, make([]byte, 0x100-len(mem))...)
			mem = append(mem, c.part...)
		}
		p := &Program{JumpSize: 5, Locals: map[string]map[string]*Known{source: {}}, Read: func(at, n uint64) []byte {
			at = min(at-0x1000, uint64(len(mem)))
			return mem[at:min(at+n, uint64(len(mem)))]
		}}
		k := &Known{Addr: 0x1000, Size: uint64(len(c.code))}
		if c.part != "" {
			p.Locals[source]["f.cold"] = &Known{Addr: 0x1100, Size: uint64(len(c.part))}
		}
		if why := p.entry(source, k, "f"); (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q, want %q", c.name, why, c.why)
		}
		p.JumpSize = 4 // arm64
		if why := p.entry(source, k, "f"); why != "" {
			t.Errorf("%s: %q on arm64", c.name, why)
		}
	}
}

// variable adds one to a file, which has n and is in memory if text is set.
func variable(f *obj.File, n, text string, kind obj.Kind) *obj.Atom {
	s := &obj.Sym{Name: n}
	s.Atom = &obj.Atom{Kind: kind, Data: []byte(text), Size: uint64(len(text)), Align: 8, Names: []*obj.Sym{s}}
	f.Defs[n] = s
	f.Atoms = append(f.Atoms, s.Atom)
	return s.Atom
}

func redirected(p *Patch) string {
	var out []string
	for _, r := range p.Redirects {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// A caller may hold the result of a function that only computes something.
func TestStale(t *testing.T) {
	loop := fn{body: "1", calls: "tag out", global: true}
	for _, c := range []struct {
		name  string
		was   funcs
		avoid string
	}{
		{"a result", funcs{"loop": loop, "tag": {result: true}}, "loop:tag"},
		{"no result", funcs{"loop": loop, "tag": {}}, ""},
		{"it prints", funcs{"loop": loop, "tag": {result: true, calls: "printf"}}, ""},
		{"it uses another result", funcs{"loop": loop, "tag": {result: true, calls: "strlen"}}, "loop:tag"},
		{"it may end the program", funcs{"loop": loop, "tag": {result: true, calls: "abort"}}, "loop:tag"},
		{"it calls something that prints", funcs{"loop": loop, "tag": {result: true, calls: "says"}, "says": {calls: "puts"}}, ""},
		{"it calls another file's function", funcs{"loop": loop, "tag": {result: true, calls: "computes"}}, "loop:tag"},
		{"it calls another file's that prints", funcs{"loop": loop, "tag": {result: true, calls: "logs"}}, ""},
		{"through another function", funcs{"loop": {calls: "mid out", global: true}, "mid": {result: true, calls: "tag"}, "tag": {result: true}}, "loop:mid mid:tag"},
		{"through one without a result", funcs{"loop": {calls: "mid out", global: true}, "mid": {calls: "tag"}, "tag": {result: true}}, "mid:tag"},
		{"it calls something unknown", funcs{"loop": loop, "tag": {result: true, body: "\xff\xd0"}}, ""},
		{"nobody calls it", funcs{"loop": {calls: "out", global: true}, "tag": {result: true}}, ""},
	} {
		now := funcs{}
		for n, f := range c.was {
			now[n] = f
		}
		changed := now["tag"]
		changed.body = "2"
		now["tag"] = changed
		p := built(file(nil, c.was), c.was)
		p.Baseline("b.c", file(nil, funcs{"computes": {result: true, global: true}, "logs": {result: true, calls: "printf", global: true}}))
		p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
		patch, err := p.Link([]Change{{Source: source, New: file(nil, now)}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range patch.Avoid {
			got = append(got, s.Name+":"+s.Result)
			if k := p.known(source, s.Name); s.From != k.Addr+12 || s.To <= s.From || s.To >= k.Addr+k.Size+1 { // behind the first call
				t.Errorf("%s: %+v, and the function is at %#x", c.name, s, k.Addr)
			}
		}
		if slices.Sort(got); strings.Join(got, " ") != c.avoid {
			t.Errorf("%s: %q must not run, want %q", c.name, got, c.avoid)
		}
	}

	// A part of the caller, and a caller that changes too.
	loop.calls += " loop.cold"
	was := funcs{"loop": loop, "loop.cold": {}, "tag": {result: true}}
	for v, want := range map[string]string{"1": "loop:tag loop:tag", "2": "loop: loop:"} {
		p := built(file(nil, was), was)
		p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
		loop := loop
		loop.body = v
		patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"loop": loop, "loop.cold": {}, "tag": {body: "2", result: true}})}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range patch.Avoid {
			got = append(got, s.Name+":"+s.Result)
		}
		if cold := p.Locals[source]["loop.cold"]; strings.Join(got, " ") != want || patch.Avoid[1].From != cold.Addr {
			t.Errorf("loop %s: %v must not run, want %s, and its part is at %+v", v, patch.Avoid, want, cold)
		}
	}

	// The caller's own code is where its last patch put it.
	loop.calls = "tag out"
	was = funcs{"loop": loop, "tag": {result: true}}
	p := built(file(nil, was), was)
	p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
	for i, v := range []string{"", "3"} {
		loop, tag := loop, was["tag"]
		loop.body = "2"
		tag.body = v
		patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"loop": loop, "tag": tag})}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && (len(patch.Avoid) != 2 || patch.Avoid[0].From != p.Globals["loop"].spans[0].From+12) {
			t.Errorf("%+v must not run, and loop is at %+v", patch.Avoid, p.Globals["loop"].spans)
		}
		live(patch)
	}

	f := file(nil, was)
	n := variable(f, "n", "\x00\x00\x00\x00", obj.Data)
	a := f.Defs["tag"].Atom
	a.Data = append([]byte("\x01\x05\x00\x00\x00\x00"), a.Data...) // n += eax
	a.Size = uint64(len(a.Data))
	a.Relocs = []obj.Reloc{{Off: 2, Kind: obj.PCRel32, Sym: n.Names[0], Add: -4}}
	p = built(f, was)
	if patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"loop": loop, "tag": {body: "2", result: true}})}}); err != nil || len(patch.Avoid) != 0 {
		t.Errorf("it writes to a variable: %v, %+v must not run", err, patch.Avoid)
	}
}

// A function that a patch added can be changed again.
func TestEntryOfPatch(t *testing.T) {
	was := funcs{"f": {body: "1", global: true}}
	p := built(file(nil, was), was)
	p.Read = func(at, n uint64) []byte { return slices.Repeat([]byte{0x90}, int(n)) }
	for i, v := range []string{"\x90\x90\x90", "\x90\x90\x90\x90"} {
		patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"f": {body: "2", calls: "added", global: true}, "added": {body: v}})}})
		if want := []string{"f", "added"}[i]; err != nil || redirected(patch) != want {
			t.Fatalf("%v, replaced %q, want %q", err, redirected(patch), want)
		}
		if n := len(patch.Code); n%16 != 0 || patch.Code[n-1] != 0xcc {
			t.Errorf("no padding: %x", patch.Code)
		}
		live(patch)
	}
	if b := p.Bytes(p.Locals[source]["added"].Addr, 8); string(b) != "\x48\x8d\x05\x00\x00\x00\x00\xe8" {
		t.Errorf("the code of added is %x", b)
	}
}
