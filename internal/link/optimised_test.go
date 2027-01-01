package link

import (
	"bytes"
	"errors"
	"fmt"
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
	weak           bool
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
		s := &obj.Sym{Name: n, Global: c.global, Weak: c.weak}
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
			k.Addr, k.Also = 0x409000, same
		}
		p.table(source, a.Names[0].Global)[a.Name()] = k
	}
	p.Baseline(source, f)
	p.Read = func(at, n uint64) []byte {
		code := bytes.Repeat([]byte{0x90}, int(n))
		for _, a := range f.Atoms {
			if k := p.Globals[a.Name()]; k != nil && k.Addr == at || p.Locals[source][a.Name()] != nil && p.Locals[source][a.Name()].Addr == at {
				copy(code, a.Data)
			}
		}
		return code
	}
	return p
}

func one(ps []*Patch, err error) (*Patch, error) {
	if err != nil {
		return nil, err
	}
	return ps[0], nil
}

func deoptimize(p *Program, f *obj.File, relies func(string) bool) (*Patch, error) {
	return one(Deoptimize([]Part{{p, []Change{{Source: source, New: f, Relies: relies}}}}))
}

func optimize(p *Program, f *obj.File) (*Patch, error) {
	return one(Optimize([]Part{{p, []Change{{Source: source, New: f}}}}))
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
		fixed            bool // n is const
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
		{name: "a constant that comes", fixed: true,
			vars: map[string]string{"n": obj.Gone}, now: map[string]string{"n": "at n"},
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}}, patched: "f"},
		{name: "a constant that goes", fixed: true,
			vars: map[string]string{"n": "at n"}, now: map[string]string{"n": obj.Gone},
			old: funcs{"f": {body: "1"}}, new: funcs{"f": {body: "2"}}, patched: "f"},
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
			was, is := file(c.vars, c.old), file(c.now, c.new)
			was.Const, is.Const = map[string]bool{"n": c.fixed}, map[string]bool{"n": c.fixed}
			p := built(was, c.old)
			p.Optimised[source] = !c.regular
			if c.foreign {
				p.Foreign[source] = "it differs"
			}
			patch, err := p.Link([]Change{{Source: source, New: is}})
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

	p = built(file(nil, at("1")), at("1"))
	patch, err := deoptimize(p, file(nil, at("1 plain")), func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	live(patch)
	all := p.Old()
	p.Left(all[:1])
	if old := p.Old(); len(all) != 2 || !slices.Equal(old, all) {
		t.Errorf("left with %v: %v still calls the others", old, all[0])
	}
	if p.Left(nil); len(p.Old()) != 0 {
		t.Errorf("left with %v", p.Old())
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
		{"a loop to its second instruction", "\x31\xc0\xff\xcf\x90\x90\x90\x75\xf9" + ret, "", "", "has a loop at its very start"},
		{"a loop behind the jump", "\x90\x90\x90\x90\x90\xff\xcf\x75\xfc" + ret, "", "", ""},
		{"a call at once", "\xff\xd0\x90\x90\x90\x90" + ret, "", "", "starts with a call"},
		{"a part that goes back", "\x31\xc0\x90\x90\x90\x90" + ret, "", "\xe9\xfd\xfe\xff\xff", "has a loop at its very start"},
		{"push first", "\x55\x48\x89\xe5\x5d" + ret, "", "", ""},
		{"push first, and a part that goes back", "\xf3\x0f\x1e\xfa\x55\x48\x89\xe5\x5d" + ret, "", "\xe9\x04\xff\xff\xff", "has a loop at its very start"},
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
		if why := p.Entry(source, k, "f"); (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q, want %q", c.name, why, c.why)
		}
		p.JumpSize = 4 // arm64
		if why := p.Entry(source, k, "f"); why != "" {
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

func never(string) bool { return false }

func TestOnlyNumbered(t *testing.T) {
	for name, want := range map[string]string{"n@": "the compiler only numbered the variable n, and", "n@#2": "the compiler only numbered the variable n, and", "n@f": "", "n": ""} {
		was, is := funcs{"g": {body: "1"}}, funcs{"g": {body: "2"}}
		old, now := file(nil, was), file(nil, is)
		variable(old, name, "1", obj.Data)
		variable(now, name, "1", obj.Data)
		l := &linker{Program: built(old, was)}
		l.checkStatics("a.c", old, now)
		if got := strings.Join(l.reasons, "; "); !strings.HasPrefix(got, want) || want == "" && got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func redirected(p *Patch) string {
	var out []string
	for _, r := range p.Redirects {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func TestDeoptimize(t *testing.T) {
	was := funcs{
		"main":  {body: "1", calls: "f g", global: true},
		"f":     {body: "1", calls: "g", global: true},
		"g":     {body: "1"},
		"taken": {body: "1", calls: "g"},
		"user":  {body: "1", takes: "taken", global: true},
	}
	plain := funcs{
		"main":   {body: "p", calls: "f g hidden", global: true},
		"f":      {body: "p", calls: "g", global: true},
		"g":      {body: "p"},
		"taken":  {body: "p", calls: "g"},
		"user":   {body: "p", takes: "taken", global: true},
		"hidden": {body: "p"}, // was only inside of main
	}
	with := func(m funcs, n string, f fn) funcs {
		out := funcs{}
		for k, v := range m {
			out[k] = v
		}
		out[n] = f
		return out
	}
	start := func() (*Program, *Patch) {
		p := built(file(nil, was), was)
		patch, err := deoptimize(p, file(nil, plain), never)
		if err != nil {
			t.Fatal(err)
		}
		return p, patch
	}

	p, patch := start()
	own := *p.Locals[source]["g"]
	if s := redirected(patch); s != "f main taken user" { // g is only called in ways that the compiler chose
		t.Errorf("replaced %q", s)
	}
	if len(patch.Avoid) != 0 {
		t.Errorf("%v must not run", patch.Avoid)
	}
	live(patch)
	if !p.Plain(source) || p.Locals[source]["g"].Addr == own.Addr || p.Locals[source]["hidden"] == nil {
		t.Errorf("g is at %#x, as before", own.Addr)
	}

	// Nothing changed.
	if patch, err := p.Link([]Change{{Source: source, New: file(nil, plain)}}); err != nil || len(patch.Redirects) != 0 {
		t.Errorf("the same source: %v, %q", err, redirected(patch))
	}

	// Old code can have a copy of what it calls in the source, also through others.
	patch, err := p.Link([]Change{{Source: source, New: file(nil, with(plain, "g", fn{body: "q"}))}})
	if err != nil || redirected(patch) != "g" || names(patch.Avoid) != "f main taken" {
		t.Errorf("g changed: %v, replaced %q, %q must not run", err, redirected(patch), names(patch.Avoid))
	}
	patch, err = p.Link([]Change{{Source: source, New: file(nil, with(plain, "hidden", fn{body: "q"}))}})
	if err != nil || names(patch.Avoid) != "main" {
		t.Errorf("hidden changed: %v, %q must not run", err, names(patch.Avoid))
	}

	// Put it back as it was.
	patch, err = optimize(p, file(nil, was))
	if err != nil || len(patch.Redirects) != 0 || len(patch.Originals) != 4 {
		t.Fatalf("back: %v, %+v", err, patch)
	}
	if !p.Plain(source) || p.Optimised[source] || p.Locals[source]["g"].Addr == own.Addr {
		t.Error("the program changed before the patch is live")
	}
	live(patch)
	if p.Plain(source) || !p.Optimised[source] || p.Locals[source]["g"].Addr != own.Addr || p.Globals["f"].jumps || len(p.old) != 0 {
		t.Errorf("not as before: %+v", p.Locals[source]["g"])
	}
	patch, err = p.Link([]Change{{Source: source, New: file(nil, with(was, "g", fn{body: "2"}))}})
	if err != nil || redirected(patch) != "g" || len(patch.Avoid) != 0 {
		t.Errorf("an edit after that: %v, replaced %q, %q must not run", err, redirected(patch), names(patch.Avoid))
	}

	// Edited in between: only that gets new code.
	p, patch = start()
	live(patch)
	if patch, err = p.Link([]Change{{Source: source, New: file(nil, with(plain, "taken", fn{body: "q", calls: "g"}))}}); err != nil {
		t.Fatal(err)
	}
	live(patch)
	patch, err = optimize(p, file(nil, with(was, "taken", fn{body: "2", calls: "g"})))
	if err != nil || redirected(patch) != "taken" || len(patch.Originals) != 3 {
		t.Errorf("back after an edit: %v, replaced %q, original %v", err, redirected(patch), patch.Originals)
	}

	// Edited before: that code comes back, and not the program's first.
	p = built(file(nil, was), was)
	edited := with(was, "f", fn{body: "2", calls: "g", global: true})
	if patch, err = p.Link([]Change{{Source: source, New: file(nil, edited)}}); err != nil {
		t.Fatal(err)
	}
	live(patch)
	second := p.Globals["f"].spans[0].From
	if patch, err = deoptimize(p, file(nil, with(plain, "f", fn{body: "q", calls: "g", global: true})), never); err != nil {
		t.Fatal(err)
	}
	live(patch)
	patch, err = optimize(p, file(nil, edited))
	if err != nil || len(patch.Redirects) != 1 || patch.Redirects[0].To != second || len(patch.Originals) != 3 {
		t.Errorf("back after an edit before it: %v, %+v, want f at %#x", err, patch, second)
	}

	// A function that counts on what its callees leave alone.
	p = built(file(nil, was), was)
	patch, err = deoptimize(p, file(nil, plain), func(n string) bool { return n == "main" || n == "g" })
	if err != nil || names(patch.Avoid) != "main" {
		t.Errorf("%v, %q must not run", err, names(patch.Avoid))
	}

	// A change that can't be put back leaves everything as it is.
	p, patch = start()
	live(patch)
	if _, err := optimize(p, file(nil, with(was, "main", fn{body: "2", calls: "f g", global: true}))); err == nil || !strings.Contains(err.Error(), "main()") {
		t.Errorf("a change in main: %v", err)
	}
	if patch, err := p.Link([]Change{{Source: source, New: file(nil, plain)}}); !p.Plain(source) || err != nil || len(patch.Redirects) != 0 {
		t.Errorf("after that: %v", err)
	}
}

func TestDeoptimizeSmall(t *testing.T) {
	was, plain := funcs{"f": {body: "1", global: true}, "g": {body: "1", global: true}}, funcs{"f": {body: "p", global: true}, "g": {body: "p", global: true}}
	p := built(file(nil, was), was)
	p.Globals["f"].Size = 3
	patch, err := deoptimize(p, file(nil, plain), never)
	if err != nil || redirected(patch) != "g" || strings.Join(patch.Stay, " ") != "f" {
		t.Fatalf("%v, %+v", err, patch)
	}
	live(patch)
	if _, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"f": {body: "q", global: true}, "g": {body: "p", global: true}})}}); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Errorf("f changed: %v", err)
	}
}

// What an optimised program has of a variable decides whether other code can
// use it.
func TestDeoptimizeVariables(t *testing.T) {
	const load, store = "\x8b\x05\x00\x00\x00\x00", "\x89\x05\x00\x00\x00\x00"
	code := func(accesses string) *obj.File {
		f := file(map[string]string{}, funcs{"f": {body: accesses + "\xc3", global: true}})
		v := variable(f, "n", "\x07\x00\x00\x00", obj.Data)
		a := f.Defs["f"].Atom
		at := uint64(len(a.Data) - len(accesses) - 1)
		for i := range len(accesses) / 6 {
			a.Relocs = append(a.Relocs, obj.Reloc{Off: at + uint64(i)*6 + 2, Kind: obj.PCRel32, Sym: v.Names[0], Add: -4})
		}
		f.SetMemory("n", "at n+0", v.Names[0])
		return f
	}
	for _, c := range []struct {
		name, before string
		uses, then   string
		kind         obj.Kind // of the program's own
		reason, late string
		avoid        string // after the second change
	}{
		{"kept", "at n+0", load + store, load + load + store, obj.Data, "", "", ""},
		{"never written", obj.Gone, load, load + load, obj.Data, "", "", ""},
		{"never read", obj.Gone, store, store + store, obj.Data, "", "", ""},
		{"never read, and then it is", obj.Gone, store, store + load, obj.Data, "", "had no copy of the variable n", ""},
		{"read and written", obj.Gone, load + store, "", obj.Data, "has no copy of the variable n", "", ""},
		{"in another form", "at n+0 94 01", load + store, "", obj.Data, "keeps the variable n in another form", "", ""},
		{"in read-only memory", "at n+0", load, load + store, obj.ROData, "", "n is a constant in the program", ""},
		{"never written, and then it is", obj.Gone, load, load + store, obj.Data, "", "", "f"},
	} {
		old := file(map[string]string{"n": c.before}, funcs{"f": {body: "1", global: true}})
		if c.before != obj.Gone {
			variable(old, "n", "\x07\x00\x00\x00", c.kind)
		}
		p := built(old, nil)
		patch, err := deoptimize(p, code(c.uses), never)
		if (c.reason == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v, want %q", c.name, err, c.reason)
			continue
		}
		if err != nil {
			continue
		}
		live(patch)
		patch, err = p.Link([]Change{{Source: source, New: code(c.then)}})
		if (c.late == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.late) {
			t.Errorf("%s: then %v, want %q", c.name, err, c.late)
		}
		if err == nil && names(patch.Avoid) != c.avoid {
			t.Errorf("%s: %q must not run, want %q", c.name, names(patch.Avoid), c.avoid)
		}
	}

	// A variable that is new since keeps its value, if the optimised code uses
	// it in the same way.
	for place, reason := range map[string]string{"at n+0": "", "at n+0 94 01": "stores the variable n in another way"} {
		p := built(file(nil, funcs{"f": {body: "1", global: true}}), nil)
		for i, f := range []*obj.File{file(nil, funcs{"f": {body: "p", global: true}}), code(load + store)} {
			patch, err := p.Link([]Change{{Source: source, New: f}})
			if i == 0 {
				patch, err = deoptimize(p, f, never)
			}
			if err != nil {
				t.Fatal(err)
			}
			live(patch)
		}
		was := p.Locals[source]["n"]
		f := code(store + load)
		f.Vars["n"] = place
		patch, err := optimize(p, f)
		if (reason == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), reason) {
			t.Errorf("new and %s: %v, want %q", place, err, reason)
		}
		if err == nil {
			if live(patch); p.Locals[source]["n"] != was {
				t.Error("the new variable began again")
			}
		}
	}
}

// Closures find the code of a lambda by its number.
func TestDeoptimizeLambdas(t *testing.T) {
	const first, second, third = "_ZZ1fvENKUlvE_clEv", "_ZZ1fvENKUlvE0_clEv", "_ZZ1fvENKUlvE1_clEv"
	src := func(lines ...int64) *obj.File {
		all, by := funcs{"_Z1fv": {body: fmt.Sprint(lines), global: true}}, map[string]obj.Lambda{}
		for i, l := range lines {
			n := []string{first, second, third}[i]
			all[n], by[n] = fn{body: fmt.Sprint("line ", l)}, obj.Lambda{File: "a.cpp", Line: l, Captures: fmt.Sprint("int of ", l)}
		}
		all["_Z1fv"] = fn{body: "1", global: true, takes: first}
		f := file(nil, all)
		f.Lambdas = by
		return f
	}
	start := func() *Program { return built(src(1, 2), nil) }
	if _, err := deoptimize(start(), src(2, 1), never); err == nil || !strings.Contains(err.Error(), first+" another number") {
		t.Errorf("other numbers without optimisation: %v", err)
	}
	for _, c := range []struct {
		name   string
		edits  [][]int64
		reason string
	}{
		{"no edit", nil, ""},
		{"one more", [][]int64{{1, 2, 3}}, "a lambda was added, removed or moved"},
		{"one more before them", [][]int64{{3, 1, 2}}, "a lambda was added, removed or moved"},
		{"one more, and gone", [][]int64{{3, 1, 2}, {1, 2}}, ""},
		{"one less", [][]int64{{2}}, "a lambda was added, removed or moved"},
		{"other places", [][]int64{{2, 1}}, "a lambda was added, removed or moved"},
	} {
		p := start()
		patch, err := deoptimize(p, src(1, 2), never)
		if err != nil {
			t.Fatal(err)
		}
		live(patch)
		last := []int64{1, 2}
		for _, e := range c.edits {
			changes := []Change{{Source: source, New: src(e...)}}
			if why := Match([]Part{{p, changes}}); why != nil {
				t.Fatalf("%s: %q", c.name, why)
			}
			patch, err := p.Link(changes)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			live(patch)
			last = e
		}
		if _, err := optimize(p, src(last...)); (err != nil) != (c.reason != "") || err != nil && !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v, want %q", c.name, err, c.reason)
		}
	}

	was, is := src(1, 2), src(1, 2)
	is.Lambdas[second] = obj.Lambda{File: "a.cpp", Line: 2, Captures: "a long"}
	if _, err := built(was, nil).Link([]Change{{Source: source, New: is}}); err == nil || !strings.Contains(err.Error(), "the captures of a lambda changed: "+second) {
		t.Errorf("other captures: %v", err)
	}
}

func TestDeoptimizeRefused(t *testing.T) {
	was := funcs{"f": {body: "1", takes: "g", global: true}, "g": {body: "1"}}
	p := built(file(nil, was), was)
	if _, err := deoptimize(p, file(nil, funcs{"f": {body: "p", global: true}}), never); err == nil || !strings.Contains(err.Error(), "a pointer to g") {
		t.Errorf("g is gone: %v", err)
	}
	p.Foreign[source] = "it differs"
	if _, err := deoptimize(p, file(nil, was), never); err == nil || !strings.Contains(err.Error(), "it differs") {
		t.Errorf("built differently: %v", err)
	}

	for _, resumes := range []string{"f.actor", "f.resume"} {
		was := funcs{"f": {body: "1", takes: resumes, global: true}, resumes: {body: "1"}, "g": {body: "1", global: true}}
		p := built(file(nil, was), was)
		if _, err := deoptimize(p, file(nil, was), never); err == nil || !strings.Contains(err.Error(), "f is a coroutine") {
			t.Errorf("%s: %v", resumes, err)
		}
		was["g"] = fn{body: "2", global: true}
		if _, err := p.Link([]Change{{Source: source, New: file(nil, was)}}); err != nil {
			t.Errorf("another function than %s: %v", resumes, err)
		}
		was[resumes] = fn{body: "2"}
		_, err := p.Link([]Change{{Source: source, New: file(nil, was)}})
		if hidden := resumes == "f.resume"; hidden != (err != nil && strings.Contains(err.Error(), "f is a coroutine")) {
			t.Errorf("a change to %s: %v", resumes, err)
		}
	}
}

// An inline function has one copy in the program. If another file has changed
// it since, that version stays.
func TestOptimizeShared(t *testing.T) {
	at := func(v string) *obj.File {
		return file(nil, funcs{"f": {body: v, global: true}, "h": {body: v, global: true, weak: true}})
	}
	p := built(at("1"), nil)
	p.Baseline("b.c", file(nil, funcs{"h": {body: "1", global: true, weak: true}}))
	for i := range 2 {
		patch, err := p.Link([]Change{{Source: "b.c", New: file(nil, funcs{"h": {body: "b", global: true, weak: true}})}})
		if i == 0 {
			patch, err = deoptimize(p, at("p"), never)
		}
		if err != nil {
			t.Fatal(err)
		}
		live(patch)
	}
	patch, err := optimize(p, at("1"))
	if err != nil || len(patch.Redirects) != 0 || len(patch.Originals) != 1 || patch.Originals[0].At != p.Globals["f"].Addr {
		t.Errorf("%v, replaced %q, original %+v", err, redirected(patch), patch.Originals)
	}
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

// Libraries can have the function that the changed one calls. If several have it,
// the loader may have taken any of them.
func TestStaleModules(t *testing.T) {
	was := funcs{"loop": {body: "1", calls: "tag out", global: true}, "tag": {result: true, calls: "computes"}}
	now := funcs{"loop": was["loop"], "tag": {body: "2", result: true, calls: "computes"}}
	for calls, want := range map[string]string{"strlen": "loop", "printf": "", "printf strlen": "loop", "strlen printf": "loop", "printf printf": ""} {
		p := built(file(nil, was), was)
		p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
		parts := []Part{{p, []Change{{Source: source, New: file(nil, now)}}}}
		for _, c := range strings.Fields(calls) {
			parts = append(parts, Part{built(file(nil, funcs{"computes": {result: true, calls: c, global: true}}), nil), nil})
		}
		ps, err := Link(parts)
		if err != nil {
			t.Fatal(err)
		}
		if got := names(ps[0].Avoid); got != want {
			t.Errorf("computes calls %s: %q must not run, want %q", calls, got, want)
		}
	}
}

// All modules that have a file switch, or none.
func TestDeoptimizeModules(t *testing.T) {
	is := func(v string) *obj.File {
		return file(nil, funcs{"f": {body: v, calls: "g", global: true}, "g": {body: v}})
	}
	a, b := built(is("1"), nil), built(is("1"), nil)
	parts := func(v string) []Part {
		c := []Change{{Source: source, New: is(v), Relies: never}}
		return []Part{{a, c}, {built(file(nil, nil), nil), nil}, {b, c}}
	}
	g := a.Locals[source]["g"]
	b.Foreign[source] = "it differs"
	if _, err := Deoptimize(parts("p")); err == nil || !strings.Contains(err.Error(), "it differs") {
		t.Errorf("one can't switch: %v", err)
	}
	if a.Locals[source]["g"] != g || a.Plain(source) || b.Plain(source) {
		t.Error("the refusal changed something")
	}
	delete(b.Foreign, source)

	ps, err := Deoptimize(parts("p"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		live(p)
	}
	if redirected(ps[0]) != "f" || redirected(ps[2]) != "f" || len(ps[1].Redirects) != 0 || !a.Plain(source) || !b.Plain(source) {
		t.Errorf("replaced %q and %q", redirected(ps[0]), redirected(ps[2]))
	}
	if ps, err = Optimize(parts("1")); err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		live(p)
	}
	if len(ps[0].Originals) != 1 || len(ps[2].Originals) != 1 || a.Plain(source) || b.Plain(source) || a.Locals[source]["g"].Addr != g.Addr {
		t.Errorf("put back %+v and %+v", ps[0].Originals, ps[2].Originals)
	}
}

func TestDeoptimizeFull(t *testing.T) {
	is := func(v string) *obj.File {
		return file(nil, funcs{"f": {body: v, calls: "g", global: true}, "g": {body: v}})
	}
	p := built(is("1"), nil)
	p.CodeEnd = p.Code
	g := p.Locals[source]["g"]
	var re *Restart
	if _, err := deoptimize(p, is("p"), never); !errors.As(err, &re) || p.Plain(source) || p.Locals[source]["g"] != g {
		t.Fatalf("no memory is left: %v", err)
	}
	p.NewPool = func(q *Program, need uint64) error {
		q.Code, q.CodeEnd = 0x700000, 0x700000+need
		return nil
	}
	patch, err := deoptimize(p, is("p"), never)
	if err != nil || patch.CodeAddr != 0x700000 || redirected(patch) != "f" {
		t.Fatalf("%v, %+v", err, patch)
	}
	if live(patch); !p.Plain(source) {
		t.Error("it isn't switched")
	}
}

// Code of the program itself can't reach a library's variable. An address can
// come from memory instead, a value can't.
func TestFarVariable(t *testing.T) {
	was, now := funcs{"f": {body: "1", global: true}}, funcs{"f": {body: "2", takes: "cerr", global: true}}
	for op, want := range map[byte]string{0x8d: "", 0x8b: "the program hasn't used cerr before"} {
		p, f := built(file(nil, was), was), file(nil, now)
		p.Lookup = func(string) (uint64, error) { return 0x7f0012345678, nil }
		f.Atoms[0].Data[1] = op
		patch, err := p.Link([]Change{{Source: source, New: f}})
		if want != "" {
			if !errors.As(err, new(*Restart)) || !strings.Contains(err.Error(), want) {
				t.Errorf("%#x: %v", op, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		slot := patch.CodeAddr + 7 + uint64(int64(int32(le.Uint32(patch.Code[3:]))))
		if string(patch.Code[:3]) != "\x48\x8b\x05" || slot < patch.DataAddr || le.Uint64(patch.Data[slot-patch.DataAddr:]) != 0x7f0012345678 {
			t.Errorf("% x with % x", patch.Code[:7], patch.Data)
		}
	}
}

func TestVariablesOfEmptyFile(t *testing.T) {
	l := &linker{patch: &Patch{}}
	l.variables(&obj.File{}, file(map[string]string{"n": "n"}, nil))
	if len(l.reasons) > 0 {
		t.Error(l.reasons)
	}
}
