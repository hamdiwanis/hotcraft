package session

import (
	"bufio"
	"cmp"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// disk is the program as it was built last, and what it was built from.
type disk struct {
	path    string
	version version
	image   *image.Image
	proof   *proof
	in      []*member
	built   map[string]compiled // by source file
	has     map[string]bool     // the program has something of these
	rest    map[string]version  // files that hotcraft can't compile, and headers they may use
}

func openDisk(exe string) (*disk, error) {
	d := &disk{path: exe, version: versions([]string{exe})[exe], built: map[string]compiled{}, proof: &proof{}}
	var err error
	d.image, err = image.Open(exe)
	d.proof.im, d.proof.built, d.proof.version = d.image, time.Unix(0, d.version.changed), d.version
	return d, err
}

// watch notes the files whose change needs a build.
func (d *disk) watch(b *build, ignored func(string) bool) {
	files := append(slices.Collect(maps.Keys(b.foreign)), b.unread.files...)
	if len(b.unread.files) > 0 {
		for _, u := range b.units {
			files = append(files, u.deps...)
		}
	}
	d.rest = versions(slices.DeleteFunc(files, ignored))
	for f, v := range d.rest {
		if saved(map[string]version{f: v}, time.Unix(0, d.version.changed)) {
			d.rest[f] = version{}
		}
	}
}

func (d *disk) current() bool { return versions([]string{d.path})[d.path] == d.version }

// ErrRebuilt means that the program on disk isn't the one that runs.
var ErrRebuilt = errors.New("the program on disk was built again")

// Rebuilt reports whether that is so.
func (s *Session) Rebuilt() bool { return !s.disk.current() }

// Again starts the program again, without a build: the executable it was
// started from, with the latest version of every source linked in before its
// own code runs. Until then the old process, if there is one, is left alone.
// Then stop has to end it. An error before that leaves everything as it was;
// a link.Restart says that the changes need a build.
func (s *Session) Again(ctx context.Context, args []string, stop func() error) (err error) {
	defer s.Until(ctx)()
	units, done, err := s.changes()
	if err != nil {
		return err
	}
	defer func() { done(err == nil) }()
	n := &Session{Loner: s.Loner, tmp: s.tmp, settings: s.settings, NoInput: s.NoInput, units: slices.Clone(s.units), entries: s.entries, others: slices.Clone(s.others), exe: s.asBuilt(), disk: s.disk, chained: s.chained, doubt: s.doubt, still: true, Rebuilds: s.Rebuilds}
	n.group.Store(s.group.Load())
	var parts []link.Unit
	for _, u := range units {
		is := link.Unit{Source: u.Source, Built: s.disk.built[u.Source].file, Latest: u.last.file, Inlined: u.Optimised() != ""}
		if n.exe.parts[u.Source].used {
			is.Keep = hooksOf(u.last.file)
		}
		parts = append(parts, is)
	}
	defer n.Until(ctx)()
	if err := n.launch(args, true); err != nil {
		return err
	}
	var p *link.Patch
	if late := n.without(s.libs); len(late) > 0 {
		err = &link.Restart{Reasons: late}
	} else {
		p, err = n.whole(parts, s.disk)
	}
	var libs along
	if err == nil {
		libs, err = n.along()
	}
	if err == nil && !s.disk.current() {
		err = ErrRebuilt
	}
	if err == nil {
		err = n.lastStop()
	}
	if err == nil {
		s.release()
		err = stop()
	}
	ahead := err == nil && len(p.Redirects)+len(p.Writes)+len(libs.redirects()) > 0
	if err == nil {
		fits, old := s.comparing(n.origins(nil))
		if n.Conn.Forks.Check(old); ahead {
			n.Conn.Forks.Fit(fits)
		}
	}
	if err == nil {
		err = n.begin(p, libs, s.disk)
	}
	if err != nil {
		n.Cmd.Process.Kill()
		<-n.Done
		n.Leave()
		mark(s.units, s.modules())
		return err
	}
	s.Ahead = ahead
	keeps := map[*obj.File]bool{}
	for _, r := range slices.Concat(p.Redirects, p.Startup) {
		if r.Name != "" {
			f := n.exe.parts[r.Source]
			now := f.unit.last
			if !keeps[now.file] {
				keeps[now.file] = true
				now.file.Keep(now.debug.read())
			}
			v := n.newBody(f, now.file, r.Name, r.Is, nil, r.Body, r.ToSize)
			v.optimised = f.unit.Optimised() != ""
			n.replaced[r.At] = &replaced{in: n.exe, at: r.At, name: r.Name, source: r.Source, live: v, to: cmp.Or(r.To, r.At)}
		}
	}
	for src, f := range n.exe.parts {
		if u := f.unit; n.exe.prog.Unsure[src] == nil {
			f.types, f.debug = u.last.types, u.last.debug
			u.pending, u.with = false, nil
		}
	}
	for _, u := range n.units {
		u.was = compiled{}
		u.pending = u.pending && !(u.lib && u.current())
	}
	n.exe.prog.Spare, n.exe.prog.Fresh = nil, s.exe.prog.Fresh
	for src, f := range s.exe.prog.Spare {
		n.exe.prog.Shelf(src, f.Compiled())
	}
	n.equip() // if it fails, the program has ended again
	s.Leave()
	s.take(n)
	s.introduce()
	s.Conn.Begun()
	return nil
}

// optimised gives the files that run without optimisation their usual commands.
// done takes that back if the program hasn't started with them.
func (s *Session) optimised() (done func(yes bool), err error) {
	var from, to []*unit
	for _, u := range s.units {
		if u.optimised != nil {
			v := u.as(*u.optimised, nil)
			v.keep = s.object(v)
			from, to = append(from, u), append(to, v)
		}
	}
	if _, errs := s.compile(to); errors.Join(errs...) != nil {
		for _, v := range to {
			os.Remove(v.keep)
		}
		return nil, errors.Join(errs...)
	}
	var kept []string
	for i, u := range from {
		kept = append(kept, u.keep)
		u.keep = ""
		s.exchange(u, to[i])
	}
	return func(yes bool) {
		for i, u := range from {
			if !yes {
				s.exchange(to[i], u)
				u.keep, u.pending = kept[i], u.pending || !u.current()
			} else if os.Remove(kept[i]); to[i].edited {
				s.speedUp(to[i])
			}
		}
	}, nil
}

// take makes a program that was started in another session this one's.
func (s *Session) take(n *Session) {
	s.Cmd, s.Done, s.door, s.visit, s.running = n.Cmd, n.Done, n.door, n.visit, n.running
	s.units, s.others, s.exe = n.units, n.others, n.exe
	s.around.gone, s.around.left, s.around.said = nil, nil, ""
	s.mistaken = errors.Join(s.mistaken, n.mistaken)
	// These use the session.
	s.connections()
	for _, m := range s.libs {
		s.lookups(m)
	}
}

// Check reports why the program can't start again without a build.
func (s *Session) Check(ctx context.Context) error {
	defer s.Until(ctx)()
	_, done, err := s.changes()
	if err == nil {
		done(false) // it still runs as it is
	}
	return err
}

// changes returns the units with the changes since the build. done says whether
// the program has started with them.
func (s *Session) changes() (units []*unit, done func(yes bool), err error) {
	if !s.disk.current() {
		return nil, nil, ErrRebuilt
	}
	if err := s.Learn(); err != nil {
		return nil, nil, err
	}
	s.around.built = append(s.around.built, s.relist()...) // it still has to be told
	s.reload()
	for _, f := range slices.Sorted(maps.Keys(s.traceless)) {
		if s.traceless[f] {
			return nil, nil, &link.Restart{Reasons: []string{fmt.Sprintf("%s changed, and only a build shows whether the program has it", filepath.Base(f))}}
		}
	}
	if len(s.around.missed) > 0 && s.Rebuilds {
		return nil, nil, &link.Restart{Reasons: s.around.options}
	} else if old := s.Lacking(); len(old) > 0 {
		return nil, nil, &link.Restart{Reasons: []string{fmt.Sprintf("%s wasn't built from %s as it is now", s.exe.name(), filepath.Base(old[0]))}}
	}
	if why, err := s.regrouped(); err != nil {
		return nil, nil, err
	} else if why = append(why, s.values()...); len(why) > 0 {
		return nil, nil, &link.Restart{Reasons: why}
	}
	if done, err = s.optimised(); err != nil {
		return nil, nil, err
	}
	units, err = s.sources()
	if err == nil {
		var why []string
		if why, err = s.later(); err == nil {
			why = slices.Concat(s.outside(), s.used(), why)
		}
		if len(why) > 0 {
			err = &link.Restart{Reasons: why}
		}
	}
	if err != nil {
		done(false)
	}
	return units, done, readable(err)
}

// asBuilt describes the program as it is on disk.
func (s *Session) asBuilt() *module {
	m := s.program(s.disk)
	if s.basis == nil { // or Learn does it
		s.fill(m, s.disk.in, func(u *unit) (compiled, string) { return s.disk.built[u.Source], "" })
	}
	return m
}

// unpatch gets ready for the program as it was built. The next Patch brings the
// changes since then back.
func (s *Session) unpatch() {
	if t := s.basis; t != nil {
		s.exe, t.real = s.asBuilt(), nil
		for u, c := range t.base { // only these were patched
			if u.was = (compiled{}); u.last.file != c.file {
				u.was = c
			}
			u.pending = u.was.file != nil || !u.current()
		}
		return
	}
	n := &s.around
	for _, m := range s.disk.in {
		if !s.disk.has[m.Source] || slices.Contains(s.units, m.of) {
			continue
		} else if missing(m.Source) {
			s.units = append(s.units, m.of)
		} else {
			n.gone = append(n.gone, m.of)
		}
	}
	for _, u := range slices.Clone(s.units) {
		if u.optimised != nil {
			s.exchange(u, u.as(*u.optimised, nil))
		}
	}
	fresh := s.exe.prog.Fresh
	s.exe, n.left, n.said = s.asBuilt(), nil, ""
	s.exe.prog.Fresh = fresh
	for _, u := range s.units {
		built := s.disk.built[u.Source]
		if u.lib {
			built, _ = u.asOf(s.exe.built)
		}
		if u.was = (compiled{}); built.file != u.last.file {
			u.was = built
		}
		if u.lib {
			u.pending = u.pending || u.was.file != nil
		} else if !u.waiting {
			u.pending, u.with = u.last.file != built.file || !u.current(), nil
		}
	}
}

// Behind reports whether Patch has something to do without another save.
func (s *Session) Behind() bool {
	return len(s.around.gone) > 0 ||
		slices.ContainsFunc(s.units, func(u *unit) bool { return u.pending }) ||
		slices.ContainsFunc(s.libs, func(m *module) bool { return len(s.behind(m, nil)) > 0 })
}

// outside says which changes since the build only a build can bring.
func (s *Session) outside() []string {
	changed := map[string]bool{}
	for f, v := range versions(slices.Collect(maps.Keys(s.disk.rest))) {
		if v != s.disk.rest[f] {
			changed[f] = true
		}
	}
	r := unread{files: s.unread.files}
	r.saved(changed, s.units)
	return slices.Concat(s.refused(changed), r.changes, s.around.options)
}

// regrouped says which sources only the program or only its build has.
func (s *Session) regrouped() (why []string, err error) {
	for _, src := range slices.Sorted(maps.Keys(s.disk.has)) {
		p := s.exe.parts[src]
		if !s.disk.has[src] {
			continue
		}
		if p != nil {
			gone, sure := s.vanished(p.unit)
			if gone && !sure {
				return nil, ErrStale
			} else if !gone && p.unit.like != src {
				continue
			}
		}
		why = append(why, filepath.Base(src)+" is gone, and the build still has it")
	}
	for _, src := range slices.Sorted(maps.Keys(s.exe.parts)) {
		if s.disk.has[src] {
			continue
		}
		if gone, sure := s.vanished(s.exe.parts[src].unit); gone && !sure {
			return nil, ErrStale
		} else if !gone {
			why = append(why, filepath.Base(src)+" is new, and the build doesn't have it")
		}
	}
	own, built := false, false
	for _, m := range s.libs {
		fi, err := os.Stat(m.path)
		own, built = own || len(m.parts) > 0, built || err != nil || !fi.ModTime().Equal(m.built)
	}
	for _, u := range s.units {
		if s.Rebuilds && own && !built && s.around.first[u.Source] == nil && s.around.listed[u.Source] != nil && !s.part(u) {
			why = append(why, filepath.Base(u.Source)+" is new, and may belong to a library")
		}
	}
	for _, m := range s.libs {
		if fi, err := os.Stat(m.path); err != nil || !fi.ModTime().Equal(m.built) {
			continue // the next program has another one
		}
		for _, src := range slices.Sorted(maps.Keys(m.parts)) {
			if gone, sure := s.vanished(m.parts[src].unit); gone && !sure {
				return nil, ErrStale
			} else if m.owns(src) && (gone || s.around.listed[src] == nil) {
				why = append(why, fmt.Sprintf("%s is gone, and %s still has its old code", filepath.Base(src), m.name()))
			}
		}
	}
	return why, nil
}

// owns reports whether a library may have code of a source, also if no other can use that.
func (m *module) owns(source string) bool {
	f := m.prog.Objects[source]
	return f == nil || m.parts[source].used || len(ownNames(f, source)) > 0
}

// Unbuilt reports whether a restart without a build can't bring the changes.
func (s *Session) Unbuilt() bool {
	if s.basis != nil {
		return false
	}
	why, err := s.regrouped()
	return (err != nil || len(why)+len(s.outside()) > 0) && !s.Rebuilt()
}

// used says what the program's sources need of new files that were removed again.
func (s *Session) used() (why []string) {
	for _, src := range slices.Sorted(maps.Keys(s.exe.parts)) {
		if s.disk.has[src] || !missing(src) {
			continue
		}
		now := map[string]*obj.File{}
		for _, u := range s.units {
			if !u.lib && s.disk.has[u.Source] {
				now[u.Source] = u.last.file
			}
		}
		w, _ := s.orphan(s.exe.parts[src].unit, now)
		why = append(why, w...)
	}
	return why
}

// sources returns the units the program is linked from, compiled as they are
// now. Those that can't be matched with it are left out if they didn't change.
func (s *Session) sources() ([]*unit, error) {
	var out, late []*unit
	unsure := s.exe.prog.Unsure
	named := !s.disk.image.Mixed() && slices.ContainsFunc(s.disk.in, func(m *member) bool { return m.locals != nil })
	for _, m := range s.disk.in {
		u := m.of
		if !s.disk.has[u.Source] {
			continue
		}
		if unsure[u.Source] == nil && m.locals == nil && (named || !s.exe.parts[u.Source].used) {
			continue
		}
		if out = append(out, u); !u.current() {
			u.keep = s.object(u)
			late = append(late, u)
			u.pending = true // if there is no restart, the next save takes it
		}
	}
	n := len(late)
	for _, u := range s.units {
		if u.lib && !u.current() && !missing(u.Source) {
			u.keep, u.pending = s.object(u), true
			late = append(late, u)
		}
	}
	_, errs := s.compile(late)
	if s.ctx.Err() != nil {
		return nil, context.Cause(s.ctx)
	} else if errors.Join(errs[:n]...) != nil {
		return nil, join(errs[:n])
	}
	now := madeFrom(out, make([]error, len(out)))
	for i, u := range late[n:] {
		if f := s.older(u, now); errs[n+i] != nil && len(f) > 0 {
			return nil, &Held{f[0], u.Source, errs[n+i]}
		}
	}
	late = late[:n]
	if slices.ContainsFunc(late, func(u *unit) bool { return !u.current() }) {
		return nil, ErrStale
	}
	var reasons []string
	out = slices.DeleteFunc(out, func(u *unit) bool {
		why := s.exe.prog.Foreign[u.Source]
		if unsure[u.Source] != nil {
			why = unsure[u.Source].Why
		}
		if why != "" && unlike(s.disk.built[u.Source].file, u.last.file) && !slices.Contains(reasons, why) {
			reasons = append(reasons, why)
		}
		return unsure[u.Source] != nil
	})
	if len(reasons) > 0 {
		return nil, &link.Restart{Reasons: reasons}
	}
	return out, nil
}

// whole links the latest objects into the program, which is held, and writes
// everything that doesn't touch the program itself.
func (s *Session) whole(units []link.Unit, d *disk) (*link.Patch, error) {
	parts, err := d.image.Parts()
	if err != nil {
		return nil, err
	}
	h, err := s.waiting(parts)
	if err != nil {
		return nil, err
	}
	p, err := s.exe.prog.Whole(units, h)
	if err != nil {
		return nil, readable(err)
	}
	for src, f := range s.exe.parts {
		if s.exe.prog.Unsure[src] == nil {
			s.exe.prog.Objects[src] = f.unit.last.file
		}
	}
	s.news = append(s.news, p)
	return p, s.writeOne(p)
}

// along is what the libraries that the program starts with get before that.
type along struct {
	mods    []*module
	patches []*link.Patch
	units   map[*part]*unit
}

func (a along) redirects() (out []link.Redirect) {
	for _, p := range a.patches {
		out = append(out, p.Redirects...)
	}
	return out
}

func (s *Session) along() (a along, err error) {
	a.mods = s.modules()
	defer s.unlink()
	q, err := s.plan(nil, &Result{})
	if err != nil {
		return a, err
	}
	q.adapt()
	if a.patches, err = link.Link(q.parts); err != nil {
		return a, readable(err)
	}
	a.units = q.by(a.patches)
	reasons, err := s.rivals()
	if err != nil {
		return a, err
	}
	other, err := q.estranged(a.patches)
	if err != nil {
		return a, err
	}
	reasons = append(append(reasons, other...), q.strange(a.patches)...)
	for i, p := range a.patches {
		m := a.mods[i]
		reasons = append(reasons, m.dates(p.Kept)...)
		for _, n := range demangle(slices.Clone(p.Fresh)) {
			reasons = append(reasons, fmt.Sprintf("the new global %s of %s has to be set up while that is loaded", n, m.name()))
		}
		if m == s.exe || len(a.redirects()) == 0 {
			continue
		}
		runs, err := s.startup(m)
		if err != nil {
			return a, err
		}
		for _, f := range runs {
			if !f.Compiler() {
				reasons = append(reasons, m.name()+" runs code while it is loaded, and that is still the old one")
				break
			}
		}
	}
	if len(reasons) > 0 {
		return a, &link.Restart{Reasons: reasons}
	}
	for _, p := range a.patches {
		if err := s.writeOne(p); err != nil {
			return a, err
		}
	}
	s.news = append(s.news, a.patches...)
	return a, s.gate(a.mods, a.patches)
}

// startup lists what a module runs while it is loaded.
func (s *Session) startup(m *module) (out []link.Entry, err error) {
	parts, err := m.im.Parts()
	if err != nil {
		return nil, err
	}
	names := m.im.Names()
	for _, p := range parts.Startup {
		b, err := s.Conn.Read(p.Addr+m.at.Slide, p.Size)
		if err != nil {
			return nil, err
		}
		size := 8
		if parts.Offsets {
			size = 4
		}
		for ; len(b) >= size; b = b[size:] {
			at := m.at.From + uint64(binary.LittleEndian.Uint32(b))
			if !parts.Offsets {
				at = binary.LittleEndian.Uint64(b)
			}
			out = append(out, link.Entry{Addr: at, Name: names[at-m.at.Slide]})
		}
	}
	return out, nil
}

// without says which changes the libraries can't get in a program that was just
// started. before are those of the last one.
func (s *Session) without(before []*module) (why []string) {
	for _, m := range slices.Concat(before, s.libs) {
		now, i := &module{built: m.built, prog: &link.Program{}}, slices.IndexFunc(s.libs, func(o *module) bool { return o.path == m.path })
		if i >= 0 {
			now = s.libs[i]
		} else if !m.prog.Lasting { // it comes later, but maybe as it was
			if fi, err := os.Stat(m.path); s.Rebuilds && err == nil {
				why = append(why, m.unclear(fi.ModTime())...)
			}
			continue
		}
		for src, p := range m.parts {
			is, unsure := now.parts[src], now.prog.Unsure[src]
			if is != nil && unsure == nil || is == nil && !now.built.Equal(m.built) || !now.precedes(p.unit) {
				continue
			}
			w := fmt.Sprintf("%s was changed after %s was built", filepath.Base(src), m.name())
			if len(newer(p.unit.files(), now.builtFrom(p.unit))) == 0 {
				w = fmt.Sprintf("the compiler options of %s changed after %s was built", filepath.Base(src), m.name())
			}
			if unsure != nil {
				w += ": " + unsure.Why
			}
			why = append(why, w)
		}
	}
	slices.Sort(why)
	return slices.Compact(why)
}

// unclear says which files' changes a library can't get when it is loaded again, as nobody
// knows what it was built from then.
func (m *module) unclear(built time.Time) (why []string) {
	is := &module{built: built}
	for src, p := range m.parts {
		if _, sure := p.unit.asOf(is.builtFrom(p.unit)); is.precedes(p.unit) && (!sure || built.Equal(m.built) && m.prog.Unsure[src] != nil) {
			why = append(why, fmt.Sprintf("%s was changed after %s was built", filepath.Base(src), m.name()))
		}
	}
	return why
}

// begin puts the changes in place and lets the program go on.
func (s *Session) begin(p *link.Patch, libs along, d *disk) error {
	parts, err := d.image.Parts()
	if err != nil {
		return err
	}
	var writes []agent.Write
	for _, w := range p.Writes {
		writes = append(writes, agent.Write{Addr: w.Addr, Prot: parts.Prot(w.Addr-s.Conn.Slide, s.Conn.Page), Data: w.Data})
	}
	var pairs [][2]uint64
	for _, r := range p.Redirects {
		code, err := s.Conn.Read(r.At, max(r.Size, s.exe.prog.JumpSize))
		if err != nil {
			return err
		}
		if _, err := s.enter(s.exe, r, code); err != nil {
			return err
		}
		pairs = append(pairs, [2]uint64{r.At, r.To})
	}
	for i, m := range libs.mods {
		s.prepare(m, libs.patches[i], libs.units)
	}
	for _, r := range libs.redirects() {
		pairs = append(pairs, [2]uint64{r.At, r.To})
	}
	c, err := s.jumps(pairs, nil, false)
	if err != nil {
		return err
	}
	if err := s.hold(); err != nil {
		return err
	}
	if s.remember(s.exe, p); len(p.Redirects) == 0 && len(writes) > 0 {
		s.memo.More = 1
	}
	for i, m := range libs.mods {
		s.remember(m, libs.patches[i])
	}
	if err := s.mark(false, nil, false); err != nil {
		return err
	}
	if err := s.Conn.Begin(c.Jumps, writes); err != nil {
		return err
	}
	for _, p := range pairs {
		s.gates.at[p[0]].set = true
	}
	for _, r := range libs.redirects() {
		s.replace(r, true)
	}
	for _, p := range libs.patches {
		p.Commit()
	}
	for p := range libs.units {
		p.types = p.next.types
		p.took()
	}
	s.settled()
	s.still = false
	return nil
}

// waiting describes the program that waits. The addresses are those in the
// process.
func (s *Session) waiting(parts *image.Parts) (*link.Held, error) {
	c := s.Conn
	h := &link.Held{Exports: parts.Exports, Imports: parts.Imports, Read: c.Read, Exact: runtime.GOOS != "darwin"}
	for _, p := range parts.Code {
		h.Code = append(h.Code, link.Stretch{Name: p.Name, Addr: p.Addr + c.Slide, Bytes: p.Bytes})
	}
	for _, r := range parts.Runtime {
		h.Runtime = append(h.Runtime, [2]uint64{r[0] + c.Slide, r[1] + c.Slide})
	}
	for _, p := range parts.Data {
		b, err := c.Read(p.Addr+c.Slide, p.Size)
		if err != nil {
			return nil, err
		}
		h.Data = append(h.Data, link.Stretch{Name: p.Name, Addr: p.Addr + c.Slide, Bytes: b})
	}
	spare, err := c.Spare()
	if err != nil {
		return nil, err
	}
	h.Threads = link.Threads{Offset: spare.Offset, Image: spare.Image, Here: spare.Here, Size: spare.Size}
	list, err := c.Images()
	if err != nil {
		return nil, err
	}
	for _, l := range list {
		if l.From <= spare.Image && spare.Image < l.To && l.TLSOffset != 0 {
			h.Threads.Module, h.Threads.Base = l.TLSModule, l.TLSOffset
		}
	}
	if h.Startup, err = s.startup(s.exe); err != nil {
		return nil, err
	}
	var libs map[string]bool
	h.Mentions = func(name string) (bool, error) {
		if libs == nil {
			var err error
			if libs, err = mentioned(int(c.PID), s.Cmd.Path); err != nil {
				return false, err
			}
		}
		return libs[name], nil
	}
	return h, nil
}

// mentioned returns all names that the shared libraries of a process define
// or refer to (Linux). macOS binds a library to other libraries by name, not
// to the program.
func mentioned(pid int, exe string) (map[string]bool, error) {
	out := map[string]bool{}
	if runtime.GOOS == "darwin" {
		return out, nil
	}
	f, err := os.Open(pause.Proc(pid, "maps"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	main, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		i := strings.IndexByte(sc.Text(), '/')
		if i < 0 || seen[sc.Text()[i:]] {
			continue
		}
		path := sc.Text()[i:]
		seen[path] = true
		if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || os.SameFile(fi, main) {
			continue
		}
		e, err := elf.Open(path)
		if err != nil {
			continue
		}
		syms, _ := e.DynamicSymbols()
		e.Close()
		for _, y := range syms {
			out[y.Name] = true
		}
	}
	return out, nil
}
