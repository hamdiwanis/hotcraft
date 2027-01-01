package session

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"debug/elf"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// The commands that hotcraft knows may not be those of the build: a changed
// option may move the members of a struct. So the first compile of each file is
// compared with the program.

// proof is what was found out about the files of a program or a library.
type proof struct {
	im      *image.Image
	built   time.Time
	version version // of its file, if known
	kept    *basis  // the texts of units that are compiled already, until Learn

	once   sync.Once
	owners map[uint64]int

	mu      sync.Mutex
	found   map[*obj.File]*finding
	details *image.Details
	names   map[uint64]string
	threads []string
}

type finding struct {
	sync.Mutex
	done bool
	why  string       // it's another build, or ""
	is   layout.Types // what the program has then
	mute bool         // it doesn't say what types it has
}

type provedKey struct {
	of     *unit
	module string
}

// proved is what a file was compiled to, by hotcraft and by the build, when the
// module turned out to have it.
type proved struct {
	file   *obj.File
	object version
}

// sameKey stands for a module and a compile of one of its files. To compare them can
// take another compile, which the next change of the file makes impossible.
type sameKey struct {
	module  string
	version version
	entry   string
	made    [sha256.Size]byte // the files that the compile read
}

func (s *Session) noted(p *proof, e *compdb.Entry, c compiled) (by *link.Rebuilt, is bool, note func(*link.Rebuilt)) {
	if p.version == (version{}) || len(c.made) == 0 {
		return nil, false, func(*link.Rebuilt) {}
	}
	all := &s.shared().same
	key := sameKey{p.im.Path, p.version, e.Key(), sha256.Sum256(fmt.Append(nil, c.made))}
	v, is := all.Load(key)
	by, _ = v.(*link.Rebuilt)
	return by, is, func(by *link.Rebuilt) { all.Store(key, by) }
}

func (p *proof) of(f *obj.File) *finding {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.found == nil {
		p.found = map[*obj.File]*finding{}
	}
	if p.found[f] == nil {
		p.found[f] = &finding{}
	}
	return p.found[f]
}

// forget frees what only more files would need.
func (p *proof) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.details != nil {
		p.details.Close()
	}
	p.details, p.names, p.threads = nil, nil, nil
}

// drop frees the texts of units that were compiled already.
func (d *disk) drop() {
	if d != nil && d.proof != nil && d.proof.kept != nil {
		d.proof.kept.close()
		d.proof.kept = nil
	}
}

// textsOf returns what has the texts of a unit that a module was built from.
func (s *Session) textsOf(m *module, u *unit) *basis {
	all := []*basis{m.proof.kept}
	if s.disk != nil {
		all = append(all, s.disk.proof.kept)
	}
	for _, t := range all {
		if t != nil && slices.Contains(t.units, u) {
			return t
		}
	}
	return cmp.Or(s.basis, s.learned)
}

// proves finds out whether a module can be from the command of a file. c is what
// that gives, for the text that the module was built from. What looks different
// because of hotcraft's own options is compiled once more without them.
func (s *Session) proves(ctx context.Context, t *basis, p *proof, e *member, c compiled) (*finding, error) {
	f := p.of(c.file)
	f.Lock()
	defer f.Unlock()
	if f.done {
		return f, nil
	}
	// A build links most object files again as they are.
	key, now := provedKey{e.of, p.im.Path}, proved{c.file, at(e.Made())}
	if was, ok := s.proved.Load(key); ok && was == now && now.object != (version{}) {
		f.done = true
		return f, nil
	}
	is := p.types(e)
	f.mute = is == nil
	what := p.differs(e, c, is, false, nil)
	note := func(*link.Rebuilt) {}
	if what != "" && e.Optimised() == "" {
		var same bool
		if _, same, note = s.noted(p, &e.of.Entry, c); same {
			f.done = true
			return f, nil
		}
		b, err := s.compileAsBuilt(ctx, t, e.of, c)
		if ctx.Err() != nil {
			return nil, cmp.Or(err, context.Cause(ctx))
		} else if err != nil {
			return &finding{why: fmt.Sprintf("hcc couldn't compare %s with the program: %v", filepath.Base(e.Source), err), is: is, mute: is == nil}, nil
		}
		if what = p.differs(e, b, is, true, nil); what != "" {
			if later, err := s.compileAsBuilt(ctx, t, e.of, c, otherTime...); err == nil {
				what = p.differs(e, b, is, true, later.file)
			}
		}
	}
	if f.done = true; what != "" {
		f.why = fmt.Sprintf("%s isn't what the command for %s in compile_commands.json gives", what, filepath.Base(e.Source))
		if !p.im.Knows(e.Source, e.Object()) {
			f.why = fmt.Sprintf("%s isn't what the command for %s in compile_commands.json gives, and hcc can't tell whether the program has %[2]s at all", what, filepath.Base(e.Source))
		}
		f.is = is
		return f, nil
	}
	if note(nil); now.object.changed <= p.built.UnixNano() && now.object == at(e.Made()) {
		s.proved.Store(key, now)
	}
	return f, nil
}

// otherTime gives other code to a function that has the time of its compile.
var otherTime = []string{"-Wno-builtin-macro-redefined", `-D__TIME__="99:99:99"`, `-D__DATE__="Xxx 99 9999"`}

// compileAsBuilt compiles a unit as it was for c.
func (s *Session) compileAsBuilt(ctx context.Context, t *basis, u *unit, c compiled, more ...string) (b compiled, err error) {
	v := &unit{Entry: u.AsBuilt(), optimised: &u.Entry}
	v.Args = append(slices.Clone(v.Args), more...)
	files := slices.Collect(maps.Keys(c.made))
	same := func() bool { return len(files) > 0 && maps.Equal(versions(files), c.made) }
	if same() {
		if b, err = s.compileWith(ctx, v, nil, "", ""); same() {
			return b, err
		}
	}
	changed := errors.New("it was changed meanwhile")
	if t == nil {
		return b, changed
	}
	r, err := t.reflect(s.tmp, true)
	if err != nil {
		return b, err
	}
	v = r.unit(v)
	if b, err = s.compileWith(ctx, v, nil, "", ""); err == nil && len(t.changed(v.in.real(b.deps))) > 0 {
		err = changed
	}
	return b, err
}

// proofs compares files with the module that they were built into.
func (s *Session) proofs(m *module, is map[*member]compiled) map[*member]*finding {
	out, ctx := map[*member]*finding{}, s.despite()
	var mu sync.Mutex
	var all sync.WaitGroup
	turn := make(chan bool, s.settings.jobs())
	for e, c := range is {
		all.Add(1)
		go func() {
			defer all.Done()
			turn <- true
			defer func() { <-turn }()
			f, err := s.proves(ctx, s.textsOf(m, e.of), m.proof, e, c)
			if err != nil {
				f = &finding{why: fmt.Sprintf("hcc couldn't compare %s with the program: %v", filepath.Base(e.Source), err), mute: true}
			}
			mu.Lock()
			defer mu.Unlock()
			out[e] = f
		}()
	}
	all.Wait()
	m.proof.forget()
	return out
}

var standard = regexp.MustCompile(`^(std|__gnu_cxx|__cxxabiv1)::`)

// differs names something that a module has from one of its files, and that
// isn't what the compiler gives. is has the module's types. asBuilt is for a
// compile without hotcraft's options, and later for one at another time.
func (p *proof) differs(e *member, c compiled, is layout.Types, asBuilt bool, later *obj.File) string {
	im, arm64 := p.im, p.im.Machine == elf.EM_AARCH64 || runtime.GOOS == "darwin"
	read := e.Optimised() == "" && e.Repeats() && p.madeBy(c, is)
	p.once.Do(func() { p.owners = im.Owners() })
	timed := func(i int, a *obj.Atom) bool {
		return later != nil && i < len(later.Atoms) && later.Atoms[i].Name() == a.Name() && !bytes.Equal(later.Atoms[i].Data, a.Data)
	}
	for i, a := range c.file.Atoms {
		if a.Name() == "" || a.Names[0].Off != 0 {
			continue
		}
		n := a.Names[0]
		name := cmp.Or(n.Raw, n.Name)
		y, ok := e.locals[name]
		if n.Global {
			y, ok = im.Globals[name]
		}
		if !ok || y.Size == 0 || n.Weak && !p.from(y.Addr, e.unit) {
			continue // the program may have another file's copy of a weak one
		}
		switch a.Kind {
		case obj.Text:
			code := im.Code(y.Addr, y.Size)
			if !read || !y.Func || len(y.Also) > 0 || asBuilt && a.Matches(code, arm64) || !asBuilt && a.Alike(code, arm64, im.Holds) || timed(i, a) {
				continue
			}
			return "the program's code of " + a.Name()
		case obj.Data, obj.BSS, obj.TLS, obj.ROData:
			if a.Section == obj.Tentative && is != nil && n.Size < y.Size {
				continue // another file has a larger one, and is has the size of this one
			}
			if n.Size != 0 && n.Size != y.Size {
				return fmt.Sprintf("the size of the program's %s, %d bytes,", a.Name(), y.Size)
			}
		}
	}
	if n := misfits(is, c.types); len(n) > 0 {
		return "the layout of the program's " + n[0]
	}
	return ""
}

// undescribed reports whether two layouts only differ in the sizes of types that
// the program's debug information declares without a description.
func undescribed(is, now string) bool {
	if is == "size <nil>" {
		return true
	}
	const none = "/<nil>"
	if !strings.Contains(is, none) {
		return false
	}
	ok, err := regexp.MatchString("^"+strings.ReplaceAll(regexp.QuoteMeta(is), none, "/(<nil>|[0-9]+)")+"$", now)
	return ok && err == nil
}

// misfits returns the types that a program has with another layout than a
// compile.
func misfits(is, now layout.Types) (out []string) {
	other := is[layout.Compiler] != now[layout.Compiler]
	for _, n := range layout.Changed(is, now) {
		if strings.HasPrefix(n, "function ") || strings.HasPrefix(n, "kind of ") || strings.HasPrefix(n, "alias ") || strings.Contains(n, "lambda") || layout.Nameless(n) || layout.Unclear(n, is[n], now[n]) {
			continue
		}
		if misfit(is[n], now[n], strings.HasPrefix(n, "variable "), other && standard.MatchString(n)) {
			out = append(out, strings.TrimPrefix(strings.TrimPrefix(n, "variable "), "enum "))
		}
	}
	return out
}

// misfit is misfits for one name. Only the size counts if the header may have
// other names inside.
func misfit(is, now string, variable, onlySize bool) bool {
	in := func(l string) string { _, f, _ := strings.Cut(l, "\t"); return f }
	lines := func(all string) []string {
		out := strings.Split(all, "\n")
		slices.SortStableFunc(out, func(a, b string) int { return strings.Compare(in(a), in(b)) })
		return out
	}
	was, others := lines(is), lines(now)
	if len(was) != len(others) {
		return false
	}
	for i, a := range was {
		b := others[i]
		if a == b || in(a) != in(b) {
			continue
		}
		a, _, _ = strings.Cut(a, "\t")
		b, _, _ = strings.Cut(b, "\t")
		if strings.Contains(a, "?") || variable && a == "void" || undescribed(a, b) {
			continue // it doesn't say
		}
		if onlySize {
			a, _, _ = strings.Cut(a, ";")
			b, _, _ = strings.Cut(b, ";")
		}
		if a != b {
			return true
		}
	}
	return false
}

// estranged says why a patch may not fit if some files of the program were built
// with other options than hotcraft knows. The others look the same either way,
// but their new code may use a type that isn't.
func (q *search) estranged(patches []*link.Patch) (reasons []string, err error) {
	var mu sync.Mutex
	var all sync.WaitGroup
	turn := make(chan bool, q.settings.jobs())
	look := func(m *module, u *unit) {
		all.Go(func() {
			turn <- true
			defer func() { <-turn }()
			why, e := q.against(m, u)
			mu.Lock()
			defer mu.Unlock()
			if err = cmp.Or(err, e); why != "" {
				reasons = append(reasons, why)
			}
		})
	}
	for i, m := range q.mods {
		for _, p := range q.behind[i] {
			if m.prog.Unsure[p.unit.Source] == nil && unlike(m.prog.Objects[p.unit.Source].Compiled(), p.next.file) {
				look(m, p.unit)
			}
		}
	}
	for _, src := range patches[0].Joined {
		look(q.exe, q.unit(src))
	}
	all.Wait()
	slices.Sort(reasons)
	return reasons, err
}

// against says why new code of a unit may not fit a module.
func (s *Session) against(m *module, u *unit) (string, error) {
	var others []*part
	for src, p := range m.parts {
		if p.other && src != u.Source {
			others = append(others, p)
		}
	}
	if len(others) == 0 {
		return "", nil
	}
	slices.SortFunc(others, func(a, b *part) int { return strings.Compare(a.unit.Source, b.unit.Source) })
	v := &unit{Entry: u.Entry, optimised: u.optimised}
	v.Args = append(slices.Clone(v.Args), "-g", "-fno-eliminate-unused-debug-types") // clang leaves out more
	all, err := s.compileWith(s.ctx, v, nil, "", "")
	if err != nil {
		return "", err
	}
	name := filepath.Base(u.Source)
	for _, p := range others {
		if n := misfits(p.types, all.types); len(n) > 0 {
			return fmt.Sprintf("%s in %s isn't laid out as %s in the program, which was built with other options", n[0], name, filepath.Base(p.unit.Source)), nil
		}
		if i := slices.IndexFunc(p.unit.deps, func(f string) bool { return slices.Contains(all.deps, f) }); p.blind && i >= 0 {
			return fmt.Sprintf("%s in the program was built with other options, and %s uses %s too", filepath.Base(p.unit.Source), name, filepath.Base(p.unit.deps[i])), nil
		}
	}
	return "", nil
}

func (p *proof) from(addr uint64, unit int) bool {
	of, ok := p.owners[addr]
	return ok && unit >= 0 && of == unit
}

// madeBy reports whether a compile is from the compiler that the module was
// built with. Another version may give other code.
func (p *proof) madeBy(c compiled, is layout.Types) bool {
	if was := is[layout.Compiler]; was != "" {
		return was == c.types[layout.Compiler]
	}
	return len(c.file.Makers) == 0 || slices.Contains(p.im.Makers, c.file.Makers[0])
}

// types reads what a module has of a file, or returns nil.
func (p *proof) types(e *member) layout.Types {
	if e.unit < 0 {
		return nil
	}
	if o := p.im.Object(e.unit); o != "" { // macOS
		if fi, err := os.Stat(o); err != nil || fi.ModTime().After(p.built) {
			return nil
		}
		is, _, _ := layout.Read(o, os.ReadFile)
		return is
	}
	p.mu.Lock()
	if p.details == nil {
		d, err := p.im.Details()
		if err != nil {
			p.mu.Unlock()
			return nil
		}
		p.details = d
		p.names, p.threads = p.im.Variables()
	}
	names, threads := p.names, p.threads
	d, addresses, err := p.details.Of(e.unit)
	p.mu.Unlock()
	if d == nil || err != nil {
		return nil
	}
	is, err := layout.ReadUnit(d, names, addresses, threads)
	if err != nil {
		return nil
	}
	return is
}
