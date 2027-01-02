package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

// around is what a session knows about files that the program has nothing of.
type around struct {
	db     string
	read   version                   // of db
	from   compdb.Files              // the files with options that its commands name
	first  map[string][]compdb.Entry // by source; what db said when the program was built
	listed map[string][]compdb.Entry // what it said last
	fresh  []compdb.Entry            // what it says now, for the next save

	files   map[string]version // sources and headers next to the program's
	folders map[string]bool    // whose files are in there
	inside  map[string]bool    // folders in those, which aren't looked at
	changed map[string]bool    // files that are new since the program was built, or changed
	came    map[string]bool    // those that are new
	arrived map[string]bool    // files since the last save; true if the build may have made them
	built   []string           // those of the last build, for the next Arrived
	looked  time.Time

	units    map[string]*unit     // of sources that were tried
	away     map[string]time.Time // sources of units that are missing, and since when
	gone     []*unit              // that the build doesn't have anymore, but the program does
	left     []*part              // that the program had once
	added    []string             // sources that are new in db
	dropped  []string
	unlisted map[string]bool      // sources that db had once, but not now
	options  []string             // why other compiler options need a restart
	missed   []string             // sources that the program was built from, but that weren't in db
	said     string               // why the last save wasn't patched
	refused  int64                // when that was last told
	standIns map[string]*unit     // by key: new sources, compiled like one of a library that is gone
	hinted   map[string]bool      // a source that is gone and a new file, on two lines: hcc has said that this may have its code
	sought   map[string]time.Time // by key: when one of standIns was compiled last
	strayed  bool                 // one of them kept the last save out
}

// NewFile is a source that the program had nothing of.
type NewFile struct {
	Source string
	Like   string // the source whose command it was compiled with, or "" if it has its own
}

// ErrNothing means that new files changed nothing.
var ErrNothing = errors.New("nothing to patch")

// Repeated is the error of the last save again: new files didn't help.
type Repeated struct{ error }

func (e *Repeated) Unwrap() error { return e.error }

// lookEvery is how often a session looks for new files.
const lookEvery = 200 * time.Millisecond

func bySource(entries []compdb.Entry) map[string][]compdb.Entry {
	out := map[string][]compdb.Entry{}
	for _, e := range entries {
		out[e.Source] = append(out[e.Source], e)
	}
	return out
}

func same(e compdb.Entry, in []compdb.Entry) bool {
	return slices.ContainsFunc(in, func(o compdb.Entry) bool { return e.Alike(o) })
}

func at(path string) version { return versions([]string{path})[path] }

func missing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

// vanished reports whether a unit's source is missing. Many editors delete a file
// for a moment when they save it, so it isn't sure at once.
func (s *Session) vanished(u *unit) (is, sure bool) {
	if !missing(u.Source) {
		delete(s.around.away, u.Source)
		return false, false
	}
	since, ok := s.around.away[u.Source]
	if !ok {
		since = time.Now()
		s.around.away[u.Source] = since
	}
	return true, time.Since(since) > lookEvery
}

// part reports whether the program or one of its libraries has something of a
// unit, or may have.
func (s *Session) part(u *unit) bool {
	return slices.ContainsFunc(s.modules(), func(m *module) bool { return m.part(u) != nil })
}

// ownUnit returns the one of a source that the program itself is built from.
func (s *Session) ownUnit(source string) *unit {
	for _, u := range s.units {
		if u.Source == source && !u.lib {
			return u
		}
	}
	return nil
}

// Lacks reports whether a new file could bring something that the program
// lacks.
func (s *Session) Lacks() bool {
	return slices.ContainsFunc(s.units, func(u *unit) bool {
		gone := false
		if _, away := s.around.away[u.Source]; away {
			_, gone = s.vanished(u)
		}
		return u.pending || u.waiting || gone && (s.exe.part(u) != nil || s.basis != nil && u.used)
	})
}

// bereft reports whether a source of a library is gone. A new one may be the same with
// another name.
func (s *Session) bereft() bool {
	return slices.ContainsFunc(s.units, func(u *unit) bool {
		if _, away := s.around.away[u.Source]; !away || !u.lib {
			return false
		}
		_, gone := s.vanished(u)
		return gone
	})
}

// Miss takes note of the sources among some missing files.
func (s *Session) Miss(files map[string]bool) {
	for _, u := range s.units {
		if files[u.Source] {
			s.vanished(u)
		}
	}
}

func objects(list []compdb.Entry) []string {
	var out []string
	for _, e := range list {
		if o := e.Object(); o != "" {
			out = append(out, o)
		}
	}
	return out
}

// nearest returns the command that the program would be built with, of those
// for one source: other programs may have it too. It goes by the object files,
// and isn't sure if several are as near to those of the program.
func nearest(list []compdb.Entry, objects []string) (best compdb.Entry, sure bool) {
	best, sure = list[0], true
	most := math.MinInt
	for _, e := range list {
		if n := near(e, objects); n > most {
			best, most, sure = e, n, true
		} else if n == most && !best.Alike(e) {
			sure = false
		}
	}
	return best, sure
}

func near(e compdb.Entry, objects []string) int {
	most := math.MinInt + 1
	for _, o := range objects {
		if o == e.Object() {
			return math.MaxInt
		}
		most = max(most, common(filepath.Dir(o), filepath.Dir(e.Object())))
	}
	return most
}

// choose returns the command of a source that the program has nothing of, and
// whether a library is built from it instead of the program.
func (s *Session) choose(list []compdb.Entry) (e compdb.Entry, lib, sure bool) {
	var own, libs []string
	for _, u := range s.units {
		if o := u.Object(); o != "" && u.lib {
			libs = append(libs, o)
		} else if o != "" && s.part(u) {
			own = append(own, o)
		}
	}
	e, sure = nearest(list, own)
	if o, ok := nearest(list, libs); near(o, libs) > near(e, own) {
		return o, true, ok
	}
	return e, false, sure
}

// Arrived returns files that matter now although the program has nothing of
// them: the list of commands, or a file with options, if that changed them, and new
// sources and headers while the program lacks something. Files lists them until
// the next Patch. Unless now is true, it only looks from time to time.
func (s *Session) Arrived(now bool) []string {
	n := &s.around
	if out := n.built; len(out) > 0 {
		n.built = nil
		return out
	}
	if !now && time.Since(n.looked) < lookEvery {
		return nil
	}
	defer func() { n.looked = time.Now() }()
	out := s.relist()
	if s.Lacks() || s.bereft() {
		out = append(out, s.survey()...)
	}
	s.gaps.built(s.units)
	s.gaps.scan(s.units)
	for _, f := range s.gaps.filled() {
		if !s.ignored(f) && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	for _, f := range out {
		n.arrived[f] = false
	}
	return out
}

// relist reads the list of commands if it or a file with options was written
// since. If it says something else then, relist returns what was written.
func (s *Session) relist() []string {
	n := &s.around
	v, wrote := at(n.db), n.from.Changed()
	recorded := record.Is(n.db)
	if !recorded && v != n.read {
		wrote = append(wrote, n.db)
	}
	if len(wrote) == 0 || !recorded && v == (version{}) {
		return nil
	}
	var entries []compdb.Entry
	var err error
	from := n.from.Copy()
	if recorded {
		for _, src := range slices.Sorted(maps.Keys(n.listed)) {
			for _, e := range n.listed[src] {
				entries = append(entries, e.Follow(from))
			}
		}
	} else if entries, err = compdb.Load(n.db, from); err != nil || len(entries) == 0 {
		return nil // it is still being written
	}
	s.settings.change(entries)
	n.read, n.from, n.fresh = v, from, nil
	if now := bySource(entries); len(now) == len(n.listed) && !slices.ContainsFunc(entries, func(e compdb.Entry) bool {
		return !slices.ContainsFunc(n.listed[e.Source], func(o compdb.Entry) bool { return e.Alike(o) && e.Object() == o.Object() })
	}) {
		return nil
	}
	n.fresh = entries
	return wrote
}

// Built says that a build has just ended. What came during it may help, but
// doesn't need another one: the build may have made it.
func (s *Session) Built() {
	n := &s.around
	last := n.built
	n.built = nil
	n.built = append(last, s.Arrived(true)...)
	for _, f := range n.built {
		n.arrived[f] = true
	}
}

// settle starts over with a new build.
func (a *around) settle(b *build) {
	*a = around{db: b.db, read: b.read, from: b.from, first: b.listed, listed: b.listed, looked: time.Now()}
	a.files, a.folders, a.inside = map[string]version{}, map[string]bool{}, map[string]bool{}
	a.changed, a.came, a.arrived = map[string]bool{}, map[string]bool{}, map[string]bool{}
	a.unlisted = map[string]bool{}
	a.away, a.units, a.standIns, a.hinted, a.sought = map[string]time.Time{}, map[string]*unit{}, map[string]*unit{}, map[string]bool{}, map[string]time.Time{}
}

func header(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".h", ".hh", ".hpp", ".hxx", ".h++", ".inc", ".inl", ".ipp", ".tcc", ".tpp", ".def":
		return true
	}
	return false
}

// survey looks at the sources and headers next to the program's files, and
// returns those that are new, or changed, since the last time.
func (s *Session) survey() []string {
	n := &s.around
	known, folders := map[string]bool{}, map[string]bool{}
	for _, u := range s.units {
		for _, f := range u.files() {
			known[f], folders[filepath.Dir(f)] = true, true
		}
	}
	for _, f := range slices.Concat(s.unread.files, slices.Collect(maps.Keys(s.foreign))) {
		known[f] = true
	}
	now := map[string]version{}
	var out []string
	var look func(dir string, old bool)
	look = func(dir string, old bool) {
		list, _ := os.ReadDir(dir)
		n.folders[dir] = true
		for _, e := range list {
			name, path := e.Name(), filepath.Join(dir, e.Name())
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "#") {
				continue // an editor's own
			}
			if e.IsDir() {
				if old {
					n.inside[path] = true
				} else if !n.inside[path] && !folders[path] {
					look(path, false)
				}
				continue
			}
			if known[path] || decl.Dialect(name) == "" && !header(name) || s.ignored(path) {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			v := version{fi.Size(), fi.ModTime().UnixNano()}
			now[path] = v
			if was, ok := n.files[path]; !old && (!ok || was != v) {
				n.changed[path], n.came[path] = true, n.came[path] || !ok
				out = append(out, path)
			}
		}
	}
	for _, d := range slices.Sorted(maps.Keys(folders)) {
		up := filepath.Dir(d)
		look(d, !n.folders[d] && (!n.folders[up] || n.inside[d]))
	}
	n.files = now
	return out
}

// reload takes over what the list of commands says now.
func (s *Session) reload() {
	n := &s.around
	if n.fresh == nil {
		return
	}
	was, now := n.listed, bySource(n.fresh)
	for src := range was {
		n.unlisted[src] = true
	}
	maps.DeleteFunc(n.unlisted, func(src string, _ bool) bool { return now[src] != nil })
	added := slices.ContainsFunc(slices.Collect(maps.Keys(now)), func(src string) bool { return was[src] == nil })
	maps.DeleteFunc(n.units, func(src string, u *unit) bool { return now[src] != nil && !same(u.Entry, now[src]) })
	s.entries, n.listed, n.fresh = n.fresh, now, nil
	other := map[string][]string{} // options to sources
	for _, u := range slices.Clone(s.units) {
		is, list := u.usual(), now[u.Source]
		switch {
		case same(*is, list):
			u.like, u.objects = "", objects(list)
		case len(list) == 0 && u.like != "":
			s.entries = append(s.entries, *is)
		case len(list) == 0 && s.exe.part(u) == nil && (s.part(u) || u.lib && n.first[u.Source] != nil):
			s.entries = append(s.entries, *is) // a library that is loaded, or will be, still has it
		case len(list) == 0 && s.exe.part(u) != nil && (missing(u.Source) || !added) && s.wanted(u):
			if missing(u.Source) {
				n.away[u.Source] = time.Time{} // the build says so too: no editor is saving it
			}
			u.like, s.entries = u.Source, append(s.entries, *is)
			n.dropped = append(n.dropped, u.Source)
		case len(list) == 0:
			s.units = slices.DeleteFunc(s.units, func(o *unit) bool { return o == u })
			s.drop(u)
			if s.exe.part(u) != nil {
				u.like = u.Source // until a build does without it too
				n.gone = append(n.gone, u)
				n.dropped = append(n.dropped, u.Source)
			}
			delete(s.exe.prog.Spare, u.Source)
			delete(s.exe.prog.Fresh, u.Source)
		default:
			e, sure := nearest(list, []string{u.Object()})
			if u.like == "" && same(e, was[u.Source]) {
				continue // reported before
			}
			options, harmless := e.Changed(is)
			if s.part(u) && (!harmless || !sure) {
				if e.Lost(is) {
					for _, m := range s.modules() {
						m.prog.Unsure[u.Source] = &link.Unsure{Why: respelled(filepath.Base(u.Source), strings.Join(options, " "))}
					}
				}
				o := strings.Join(options, " ")
				other[o] = append(other[o], u.Source)
				continue
			}
			v := u.again(e, list)
			v.since = time.Unix(0, max(n.read.changed, n.from.Latest()))
			s.exchange(u, v)
		}
	}
	for _, src := range slices.Sorted(maps.Keys(now)) {
		if was[src] != nil || slices.ContainsFunc(s.units, func(u *unit) bool { return u.Source == src }) {
			continue
		}
		n.added = append(n.added, src)
		n.gone = slices.DeleteFunc(n.gone, func(u *unit) bool { return u.Source == src }) // the save before wasn't patched
		n.dropped = slices.DeleteFunc(n.dropped, func(o string) bool { return o == src })
		e, lib, sure := s.choose(now[src])
		if !sure {
			s.others = append(s.others, src)
			continue
		}
		u := &unit{Entry: e, key: e.Key(), lib: lib, objects: objects(now[src]), news: true}
		back := s.exe.parts[src] != nil && s.exe.prog.Objects[src] != nil
		if back { // the program still has it
			p := s.exe.parts[src]
			lib, u = false, p.unit.again(e, now[src])
			p.unit = u
		}
		s.units = append(s.units, u)
		for _, m := range s.disk.in {
			if m.Source == src {
				m.of = u // it's back
			}
		}
		s.exe.prog.Fresh[src] = !lib && !back
		if !lib && !s.disk.has[src] && s.exe.im.Mentions(src, e.Object()) {
			n.missed = append(n.missed, src)
			if s.Rebuilds {
				n.options = append(n.options, listedLate(src))
			}
		}
		delete(n.units, src)
	}
	for _, o := range slices.Sorted(maps.Keys(other)) {
		who := filepath.Base(other[o][0])
		if n := len(other[o]); n > 1 {
			who = fmt.Sprintf("%d files", n)
		}
		n.options = append(n.options, respelled(who, o))
	}
}

// again returns the unit for another command, with what is known of it.
func (u *unit) again(e compdb.Entry, list []compdb.Entry) *unit {
	v := u.as(e, nil)
	if u.optimised != nil {
		v = u.as(e.Unoptimised(), &e)
	}
	v.last, v.was, v.pending, v.like, v.objects, v.news = u.last, u.was, u.pending, "", objects(list), true
	v.past, v.gap = slices.Clone(u.past), u.gap
	return v
}

func respelled(who, options string) string {
	return fmt.Sprintf("the compiler options of %s changed: %s", who, options)
}

func listedLate(source string) string {
	return fmt.Sprintf("the program was built from %s before compile_commands.json had it", filepath.Base(source))
}

// Patch brings the program up to date with the changed files. If current is
// given, it reports whether they are still as they were before the call.
//
// Changes that didn't get into the program are tried again with the next
// save: another file of the same save may have had a mistake.
func (s *Session) Patch(ctx context.Context, files map[string]bool, current func() bool) (*Result, error) {
	defer s.Until(ctx)()
	if len(files) > 0 { // the save may need a command that was just added
		s.relist()
	}
	if s.basis != nil {
		early := s.touches(files)
		s.learning.Store(len(early) != 1)
		defer s.learning.Store(false)
		began := time.Now()
		made, err := s.sideBySide(files, early, current)
		if err == nil {
			took := time.Since(began)
			res, done, err := s.alone(files, early, made, current)
			if done {
				if res != nil {
					res.Compile += took
				}
				return res, err
			}
		}
		if err == nil {
			if err = s.Learn(); err == nil {
				for _, u := range early {
					u.take(made)
				}
			}
		}
		if err != nil && !s.cut(err) {
			for _, u := range early {
				u.pending = true
			}
			s.unread.saved(s.known(files), s.units)
			s.untold = append(s.untold, s.refused(files)...)
		}
		if err != nil {
			return nil, err
		}
	}
	n, began := &s.around, time.Now().UnixNano()
	if len(files) > 0 {
		s.relist() // that may have taken a while
	}
	n.strayed = false
	s.reload()
	gained := s.gaps.gained(files)
	hit := map[*unit]bool{}
	waiting := false
	for _, u := range s.units {
		if gained[u] {
			u.made = nil
		}
		if u.news || gained[u] || u.uses(files) {
			hit[u] = true
			if files[u.Source] && s.exe.prog.Spare[u.Source] != nil && !u.lib {
				s.exe.prog.Fresh[u.Source] = true
			}
		} else if u.waiting && len(files) > 0 { // or what the program had before comes back first
			waiting = true
		}
	}
	s.regroup(hit)
	maps.DeleteFunc(hit, func(_ *unit, is bool) bool { return !is })
	var res *Result
	var err error
	var re *link.Restart
	if len(n.options) > 0 && s.Rebuilds {
		for u := range hit {
			u.pending = true
		}
		err = &link.Restart{Reasons: n.options}
	} else if res, err = s.save(files, hit, waiting, current); waiting && len(hit) > 0 && errors.As(err, &re) {
		res, err = s.save(files, hit, false, current)
	}
	if s.cut(err) || errors.Is(err, ErrWaiting) {
		return nil, err
	}
	last := n.refused - int64(coarse)
	later := slices.ContainsFunc(slices.Collect(maps.Keys(n.arrived)), func(f string) bool { return !n.arrived[f] && touched(f) >= last })
	clear(n.arrived)
	for _, u := range s.units {
		u.news = false
	}
	if err != nil {
		again := err.Error() == n.said
		n.said = err.Error()
		if again && len(hit) == 0 && len(s.refused(files)) == 0 && !n.strayed && (!later || !s.Rebuilds || !errors.As(err, &re)) {
			return nil, &Repeated{err}
		}
		n.refused = began
		return nil, err
	}
	if !slices.ContainsFunc(s.units, func(u *unit) bool { return u.pending || u.waiting }) {
		n.said = ""
	}
	res.Listed, res.Dropped, res.Options = n.added, n.dropped, n.options
	res.Listed = slices.DeleteFunc(res.Listed, func(src string) bool {
		return n.listed[src] == nil || s.exe.prog.Objects[src] != nil || slices.ContainsFunc(res.New, func(f NewFile) bool { return f.Source == src })
	})
	res.Dropped = slices.DeleteFunc(res.Dropped, func(src string) bool {
		return n.listed[src] != nil || slices.ContainsFunc(res.Taken, func(m link.Move) bool { return m.From == src })
	})
	for _, src := range n.missed { // only its next save needs a build
		res.Listed = slices.DeleteFunc(res.Listed, func(o string) bool { return o == src })
		res.Notes = append(res.Notes, listedLate(src))
		s.exe.prog.Unsure[src] = &link.Unsure{Why: listedLate(src)}
		if u := s.ownUnit(src); u != nil && !u.pending {
			s.exe.prog.Unsure[src].File = u.last.file
		}
	}
	n.added, n.dropped, n.options, n.gone, n.missed = nil, nil, nil, nil, nil
	if len(hit) == 0 && len(res.Left)+len(res.Patched)+len(res.New)+len(res.Taken)+len(res.Listed)+len(res.Dropped)+len(res.Options)+len(res.Notes)+len(res.Filling) == 0 {
		return nil, ErrNothing
	}
	return res, nil
}

// A search looks for new files that have what the changed ones need.
type search struct {
	*Session
	saved   []*unit
	mods    []*module   // the first is the program itself
	parts   []link.Part // of the same; the files that a module has nothing of come last
	behind  [][]*part   // the others
	carried carry
	more    []*unit // of the files that it found
	asked   map[string]bool
	hints   []string
	took    time.Duration
	shown   bool
	broken  []string     // new files that the program needs, but that don't compile now
	orphans link.Restart // what still needs files that are gone
}

func (q *search) add(u *unit, c link.Change) {
	c.Source, c.New = u.Source, u.last.file
	q.exe.prog.Optimised[u.Source] = u.Optimised() != ""
	q.parts[0].Changes = append(q.parts[0].Changes, c)
}

func (q *search) change(source string) *link.Change {
	list := q.parts[0].Changes
	if i := slices.IndexFunc(list, func(c link.Change) bool { return c.Source == source }); i >= 0 {
		return &list[i]
	}
	return nil
}

// match gives the unnamed types of all changed files their numbers.
func (q *search) match(carry bool) []string {
	for _, p := range q.parts {
		for i := range p.Changes {
			p.Changes[i].Carry = carry
		}
	}
	reasons := link.Match(q.parts)
	for i, list := range q.behind {
		for j, p := range list {
			p.next = q.due(p, q.saved)
			if f := q.parts[i].Changes[j].New; f != p.next.file {
				p.next.file, p.next.types = f, renamed(p.next.types, f)
			}
		}
	}
	return reasons
}

// adapt prepares the changes for link, after match.
func (q *search) adapt() {
	for i, part := range q.parts {
		for j := range part.Changes {
			c := &part.Changes[j]
			if j >= len(q.behind[i]) {
				if c.New != nil {
					c.Keep, c.Recast = hooksOf(c.New), q.recast(i, c.Source, nil, q.types(i, c.Source))
				}
				continue
			}
			p := q.behind[i][j]
			c.Fresh, c.Recast = q.carried.fresh[p], q.recast(i, c.Source, p.types, p.next.types)
			if c.Longer = nil; len(q.carried.names) == 0 {
				c.Longer = p.longer()
			}
			if p.used {
				c.Keep = hooksOf(c.New)
			}
			if c.Apart != nil {
				c.Apart = c.Apart.Follow(c.New)
			}
		}
	}
}

// recast lists the functions whose parameters or result changed, also of those
// that were in another file, or static.
func (q *search) recast(m int, source string, old, now layout.Types) (out []string) {
	for _, n := range layout.Changed(old, now) {
		if v, ok := strings.CutPrefix(n, "function "); ok && !q.carried.types[n] {
			out = append(out, symbol(v))
		}
	}
	new, symbols := layout.Types{}, map[string]string{}
	for n, l := range now {
		if v, ok := strings.CutPrefix(n, "function "); ok && old[n] == "" {
			new[link.Bare(v)], symbols[link.Bare(v)] = l, symbol(v)
		}
	}
	if len(new) == 0 {
		return out
	}
	lost := func(was, now layout.Types) {
		gone := layout.Types{}
		for n, l := range was {
			if v, ok := strings.CutPrefix(n, "function "); ok && now[n] == "" {
				gone[link.Bare(v)] = l
			}
		}
		for _, n := range layout.Changed(gone, new) {
			out = append(out, symbols[n])
		}
	}
	lost(old, now)
	for src, p := range q.mods[m].parts {
		if c := q.change(src); m == 0 && c != nil && c.New == nil {
			lost(p.types, nil)
		} else if src != source {
			lost(p.types, q.due(p, q.saved).types)
		}
	}
	for _, t := range q.mods[m].past {
		lost(t, nil)
	}
	return out
}

func (q *search) find(names []string, listed bool) bool {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return q.asked[n] })
	for _, n := range names {
		q.asked[n] = true
	}
	t := time.Now()
	found, hints := q.search(names, listed, func(u *unit) bool { return q.change(u.Source) != nil })
	q.took += time.Since(t)
	for _, u := range found {
		q.add(u, link.Change{Stray: !slices.Contains(q.units, u), Old: !q.around.changed[u.Source]})
	}
	q.more, q.hints = append(q.more, found...), append(q.hints, hints...)
	return len(found) > 0
}

// gone adds the files that are gone, and new ones that took over their
// functions. If something changed that one of them was made from, its code can't
// stay as it is.
func (q *search) gone() {
	remove := func(source string) {
		q.parts[0].Changes = append(q.parts[0].Changes, link.Change{Source: source})
	}
	for _, u := range q.around.gone {
		remove(u.Source)
	}
	for _, u := range q.units {
		if why := q.replaced(u); why != "" {
			q.orphans.Reasons = append(q.orphans.Reasons, why)
			continue
		}
		if _, gone := q.vanished(u); !gone && u.like != u.Source {
			continue
		}
		f, part := q.exe.prog.Objects[u.Source], q.exe.part(u) != nil
		var names []string
		if f != nil && part {
			names = functions(f)
			q.find(names, false)
		}
		now := maps.Clone(q.exe.prog.Objects)
		for _, c := range q.parts[0].Changes {
			now[c.Source] = c.New
		}
		if u.pending {
			if why, needs := q.orphan(u, now); len(why) > 0 {
				q.orphans.Reasons, q.orphans.Missing = append(q.orphans.Reasons, why...), append(q.orphans.Missing, needs...)
				continue
			}
		}
		if u.lib {
			continue
		} else if f == nil || !part {
			if q.exe.prog.Spare[u.Source] != nil {
				remove(u.Source)
			}
		} else if u.pending || q.released(u, now) || slices.ContainsFunc(names, func(n string) bool {
			return slices.ContainsFunc(q.parts[0].Changes, func(c link.Change) bool {
				return c.New != nil && c.New.Defs[n] != nil && c.New.Defs[n].Atom != nil
			})
		}) {
			remove(u.Source)
		}
	}
}

// replaced says that another file of a library now has functions of one that is gone. Only a
// build can take that out of the library.
func (q *search) replaced(u *unit) string {
	if !u.lib || !q.dropped(u.Source) {
		return ""
	}
	for i, m := range q.mods {
		f := m.prog.Objects[u.Source]
		if m.part(u) == nil || f == nil {
			continue
		}
		for _, c := range q.parts[i].Changes {
			if c.Source != u.Source && c.New != nil && slices.ContainsFunc(functions(f), func(n string) bool { return defines(c.New, n) }) {
				return fmt.Sprintf("%s is gone, and %s still has its old code", filepath.Base(u.Source), m.name())
			}
		}
	}
	return ""
}

// released reports whether this save ends the last use of what only this file has: another
// one may have its variables now.
func (q *search) released(u *unit, now map[string]*obj.File) bool {
	if !q.wanted(u) {
		return false
	}
	delete(now, u.Source)
	why, _ := q.orphan(u, now)
	return len(why) == 0
}

// wanted reports whether the program still uses what only this file has.
func (s *Session) wanted(u *unit) bool {
	files := maps.Clone(s.exe.prog.Objects)
	delete(files, u.Source)
	why, _ := s.orphan(u, files)
	return len(why) > 0
}

// orphan says who still needs a file that is gone, and what of it. A build
// would fail then. files has the latest objects of the program's sources.
func (s *Session) orphan(u *unit, files map[string]*obj.File) (why, names []string) {
	base := filepath.Base(u.Source)
	for _, m := range s.libs {
		if m.part(u) != nil {
			why = append(why, fmt.Sprintf("%s is gone, and %s still has its old code", base, m.name()))
		}
	}
	if s.exe.part(u) == nil {
		return why, nil
	}
	f := s.exe.prog.Objects[u.Source]
	if f == nil || f.Defs["main"] != nil {
		return append(why, fmt.Sprintf("%s is gone, and %s still has its old code", base, s.exe.name())), nil
	}
	maps.DeleteFunc(files, func(src string, f *obj.File) bool { return f == nil || missing(src) })
	for _, m := range s.libs {
		for src, f := range m.prog.Objects {
			if files[src] == nil {
				files[src] = f
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(files)) {
		if s.exe.prog.Objects[src] == nil && !slices.ContainsFunc(s.libs, func(m *module) bool { return m.prog.Objects[src] != nil }) {
			continue
		}
		list := slices.DeleteFunc(uses(files[src], func(n string) bool { return defines(f, n) }), func(n string) bool {
			return slices.ContainsFunc(slices.Collect(maps.Values(files)), func(f *obj.File) bool { return defines(f, n) })
		})
		if len(list) > 0 {
			why = append(why, fmt.Sprintf("%s is gone, but %s still uses %s", base, filepath.Base(src), strings.Join(demangle(list), ", ")))
			names = append(names, list...)
		}
	}
	return why, names
}

// link links the changes. If the program itself uses something that it doesn't
// have, or one of its functions isn't where it was, link looks for it in new
// files. When a library is being loaded, it doesn't.
func (q *search) link(look bool) (patches []*link.Patch, err error) {
	defer func() {
		if slices.ContainsFunc(q.more, func(u *unit) bool { return !u.current() }) {
			err = ErrStale
		}
	}()
	for {
		patches, err = link.Link(q.parts)
		var re *link.Restart
		switch {
		case errors.As(err, &re):
			if !look || len(re.Missing) == 0 || !q.find(re.Missing, true) {
				re.Reasons = append(re.Reasons, q.hints...)
				return nil, err
			}
		case err != nil:
			return nil, err
		case !look:
			return patches, nil
		default:
			p := patches[0]
			if !q.find(append(p.Lost, slices.DeleteFunc(p.Libs, q.exe.prog.Refers)...), false) && !q.show(p.Joined) {
				return patches, nil
			}
		}
		if len(q.broken) > 0 {
			return nil, &link.Restart{Reasons: q.broken, Broken: true}
		}
		carry := len(q.carried.types) > 0
		if reasons := q.match(carry); len(reasons) > 0 {
			return nil, &link.Restart{Reasons: reasons}
		}
		if carry {
			q.carried, _ = q.carry(slices.Concat(q.behind...))
		}
		q.adapt()
	}
}

// show compiles files again whose debug information wasn't kept, as the
// program had nothing of them.
func (q *search) show(joined []string) bool {
	if q.shown {
		return false
	}
	q.shown = true
	t := time.Now()
	defer func() { q.took += time.Since(t) }()
	again := false
	for _, src := range joined {
		u := q.unit(src)
		if u.keep != "" && !missing(u.keep) {
			continue
		}
		again = true
		u.keep = q.object(u)
		var ce *CompileError
		if _, errs := q.compile([]*unit{u}); errors.As(errs[0], &ce) {
			q.broken = append(q.broken, fmt.Sprintf("the change needs %s, but that doesn't compile:\n%s", filepath.Base(src), ce.Output))
			continue
		}
		if !slices.Contains(q.more, u) {
			q.more = append(q.more, u)
		}
		if c := q.change(src); c != nil {
			c.New = u.last.file
		} else {
			q.add(u, link.Change{Stray: true, Old: true})
		}
	}
	return again
}

// unit returns the one that a joined file is from.
func (q *search) unit(source string) *unit { return cmp.Or(q.ownUnit(source), q.around.units[source]) }

// types returns those that a file has after the patch.
func (q *search) types(m int, source string) layout.Types {
	for _, p := range q.behind[m] {
		if p.unit.Source == source {
			return p.next.types
		}
	}
	if p := q.mods[m].parts[source]; p != nil {
		return p.types
	}
	u := q.unit(source)
	if c := q.change(source); c != nil && c.New != u.last.file {
		return renamed(u.last.types, c.New)
	}
	return u.last.types
}

// functions returns the names of a file's functions that others can call.
func functions(f *obj.File) []string {
	var out []string
	for n, d := range f.Defs {
		if d.Atom != nil && d.Atom.Kind == obj.Text && d.Global && !d.Weak {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// search compiles files that the program has nothing of, and returns those
// that define one of the symbols. Only new ones count, or a project's leftovers
// would end up in the program, and if listed is set those that the build has a
// command for. If there is more to say, hints has it.
func (s *Session) search(symbols []string, listed bool, have func(*unit) bool) (found []*unit, hints []string) {
	if len(symbols) == 0 {
		return nil, nil
	}
	s.survey()
	n := &s.around
	word := words(symbols)
	mentions := func(path string) bool {
		b, err := os.ReadFile(path)
		return err == nil && word.Match(b)
	}
	defines := func(u *unit) bool {
		return slices.ContainsFunc(symbols, func(n string) bool {
			d := u.last.file.Defs[n]
			return d != nil && d.Atom != nil && d.Global
		})
	}
	var try, old []*unit
	for _, u := range s.units {
		switch {
		case s.part(u) || have(u) || !u.lib && s.exe.prog.Spare[u.Source] != nil && u.current() || !mentions(u.Source):
		case u.lib:
			hints = append(hints, fmt.Sprintf("%s may have it, but it is built into a library", filepath.Base(u.Source)))
		default:
			try = append(try, u)
		}
	}
	files := slices.Concat(slices.Collect(maps.Keys(n.files)), s.others)
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		if n.unlisted[f] || decl.Dialect(f) == "" || !n.changed[f] && !listed && n.listed[f] != nil || !mentions(f) {
			continue
		}
		u := n.units[f]
		if u == nil {
			var why string
			if u, why = s.outsider(f); u == nil {
				hints = append(hints, fmt.Sprintf("%s may have it, but %s", filepath.Base(f), why))
				continue
			}
			n.units[f] = u
		}
		if !n.changed[f] && n.listed[f] == nil {
			old = append(old, u)
		} else if !have(u) {
			try = append(try, u)
		}
	}
	for _, u := range try {
		u.keep = s.object(u)
	}
	_, errs := s.compile(try)
	for i, u := range try {
		var ce *CompileError
		if errors.As(errs[i], &ce) {
			hints = append(hints, fmt.Sprintf("%s may have it, but doesn't compile:\n%s", filepath.Base(u.Source), ce.Output))
		} else if errs[i] == nil && defines(u) {
			found = append(found, u)
		}
	}
	if len(found) > 0 || len(old) == 0 {
		return found, hints
	}
	old = old[:min(4, len(old))]
	_, errs = s.compile(old)
	for i, u := range old {
		if errs[i] == nil && defines(u) {
			hints = append(hints, fmt.Sprintf("%s has it, but was there before, and %s doesn't have it. If it belongs to the program, save it", filepath.Base(u.Source), s.list()))
		}
	}
	return nil, hints
}

func (s *Session) list() string {
	if record.Is(s.around.db) {
		return "the build"
	}
	return "compile_commands.json"
}

// outsider returns a unit for a file that the session has none of, with its own
// command or that of the program's most similar source. If it can't, why says
// so.
func (s *Session) outsider(file string) (u *unit, why string) {
	if l := s.around.listed[file]; l != nil {
		e, lib, sure := s.choose(l)
		if lib {
			return nil, "it is built into a library"
		} else if !sure {
			return nil, fmt.Sprintf("it is built %d times with different options, and hcc can't tell which of them belongs to the program", len(l))
		}
		return &unit{Entry: e, key: e.Key(), objects: objects(l)}, ""
	}
	var best *unit
	most := math.MinInt
	for _, u := range s.units {
		if !u.lib && !s.part(u) || decl.Dialect(u.Source) != decl.Dialect(file) {
			continue
		}
		if n := common(filepath.Dir(u.Source), filepath.Dir(file)); n > most || n == most && best.lib && !u.lib {
			best, most = u, n
		}
	}
	if best != nil && best.lib {
		return nil, "it is next to the files of a library, and hotcraft can't add a file to one"
	}
	if best == nil {
		return nil, fmt.Sprintf("the program has no other file in %s, so its compiler options aren't known", decl.Dialect(file))
	}
	e := best.usual().For(file)
	e.Join(s.entries)
	return &unit{Entry: e, key: e.Key(), like: best.Source, objects: objects([]compdb.Entry{e})}, ""
}

// common returns how close two folders are to each other.
func common(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	n := 0
	for n < min(len(as), len(bs)) && as[n] == bs[n] {
		n++
	}
	return 2*n - len(as) - len(bs)
}

var mangled = regexp.MustCompile(`^_+Z(?:T[VTISWH])?(?:N[rVK]*[RO]?)?(?:S[a-z])?`)

// words matches the names of symbols in a source.
func words(symbols []string) *regexp.Regexp {
	var out []string
	for _, n := range symbols {
		if p := mangled.FindString(n); p != "" {
			rest := n[len(p):]
			n = ""
			for {
				var size, digits int
				if _, err := fmt.Sscanf(rest, "%d", &size); err != nil {
					break
				}
				for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
					digits++
				}
				if size <= 0 || digits+size > len(rest) {
					break
				}
				n, rest = rest[digits:digits+size], rest[digits+size:]
			}
			if n == "" {
				n = "operator"
			}
		}
		n = strings.TrimLeft(n, "_")
		if n = regexp.QuoteMeta(n); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return regexp.MustCompile(`\b_*(` + strings.Join(out, "|") + `)\b`)
}

// strange returns the types and variables that a patch's new files, or files
// that took over functions, see in another way than the program.
func (q *search) strange(patches []*link.Patch) []string {
	var out []string
	check := func(source string, old, now layout.Types, shared func(string) bool) {
		for _, n := range layout.Changed(old, now) {
			if v, ok := strings.CutPrefix(n, "blocks of "); ok && shared(n) {
				out = append(out, mixed(v))
			} else if shared(n) && !strings.HasPrefix(n, "function ") {
				out = append(out, fmt.Sprintf("%s in %s isn't laid out as in the program", strings.TrimPrefix(strings.TrimPrefix(n, "kind of "), "alias "), filepath.Base(source)))
			}
		}
	}
	for _, src := range patches[0].Joined {
		now, own := q.types(0, src), map[string]bool{}
		for _, p := range q.exe.parts {
			for n := range p.types {
				own[n] = true
			}
			check(src, p.types, now, q.exe.shared)
		}
		for _, was := range q.exe.past {
			check(src, was, now, q.exe.shared)
		}
		for _, m := range q.libs {
			for _, p := range m.parts {
				check(src, p.types, now, func(n string) bool { return !own[n] && q.exe.shared(n) })
			}
		}
	}
	for i, p := range patches {
		for _, move := range p.Moves {
			old := q.mods[i].past[move.From]
			if p := q.mods[i].parts[move.From]; p != nil {
				old = p.types
			}
			check(move.To, old, q.types(i, move.To), func(n string) bool { return !strings.Contains(n, "(lambda") && !strings.Contains(n, "<lambda") })
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// shared reports whether a type or variable of one file is the same in all
// others.
func (m *module) shared(name string) bool {
	for _, of := range []string{"variable ", "enum of ", "blocks of "} {
		if v, ok := strings.CutPrefix(name, of); ok {
			return m.prog.HasGlobal(v)
		}
	}
	name = strings.TrimPrefix(strings.TrimPrefix(name, "kind of "), "enum ")
	unnamed := strings.HasPrefix(name, "::") || strings.Contains(name, "::::")
	return !unnamed && !strings.HasPrefix(name, "alias ") && !layout.Nameless(name)
}

// known returns the files of a save that the build may have used already.
func (s *Session) known(files map[string]bool) map[string]bool {
	n, out := &s.around, maps.Clone(files)
	maps.DeleteFunc(out, func(f string, _ bool) bool {
		_, arrived := n.arrived[f]
		return arrived && (n.came[f] || decl.Dialect(f) != "")
	})
	return out
}

// back returns the types that are new in a file and were in another one with
// another layout. If the program still had them, that file would say so.
func (q *search) back(p *part) (out []string) {
	past := slices.Collect(maps.Values(p.in.past))
	for _, o := range p.in.parts {
		if o != p {
			gone, now := maps.Clone(o.types), q.due(o, q.saved).types
			maps.DeleteFunc(gone, func(n, _ string) bool { return now[n] != "" })
			past = append(past, gone)
		}
	}
	for _, was := range past {
		for _, n := range layout.Changed(was, p.next.types) {
			if p.types[n] == "" && p.in.shared(n) && !strings.HasPrefix(n, "function ") {
				out = append(out, n)
			}
		}
	}
	return out
}

// unlisted returns the commands of files that a new build has, but its list of
// commands doesn't.
func (s *Session) unlisted(b *build, im *image.Image, libs []*image.Image) []compdb.Entry {
	var out []compdb.Entry
	for _, u := range s.units {
		if u.like == "" || b.listed[u.Source] != nil || slices.Contains(b.unread.files, u.Source) || missing(u.Source) {
			continue
		}
		if _, errs := s.compile([]*unit{u}); errs[0] == nil && slices.ContainsFunc(functions(u.last.file), func(n string) bool { return im.Globals[n].Addr != 0 }) {
			out = append(out, u.Entry)
		}
	}
	added := func(f string) bool {
		return slices.ContainsFunc(out, func(e compdb.Entry) bool { return e.Source == f })
	}
	before := func(f string) bool {
		return s.exe != nil && slices.ContainsFunc(s.modules(), func(m *module) bool { return m.im.Describes(f) })
	}
	t := &hunt{until: time.Now().Add(time.Minute), saved: func(string) bool { return true }}
	var gone []*unit
	for _, u := range s.units {
		if missing(u.Source) {
			gone = append(gone, u)
		}
	}
	var news []string
	for _, im := range append(slices.Clone(libs), im) {
		news = append(news, slices.DeleteFunc(im.Sources(), func(f string) bool {
			return b.listed[f] != nil || slices.Contains(b.unread.files, f) || decl.Dialect(f) == "" || missing(f) || added(f) || before(f)
		})...)
	}
	found := s.standIns(gone, distinct(news), t)
	for _, u := range gone {
		for _, v := range found[u] {
			if !added(v.Source) && (u.last.file == nil || len(inBoth(u.last.file, u.Source, v.last.file, v.Source)) > 0) {
				out = append(out, v.Entry)
			}
		}
	}
	s.hint(t)
	return out
}

// adopt keeps the new files of a patch that is loaded, but may not go live.
func (s *Session) adopt(p *link.Patch) {
	for _, src := range p.Joined {
		if u := s.around.units[src]; u != nil && s.ownUnit(src) == nil {
			s.units = append(s.units, u)
			s.others = slices.DeleteFunc(s.others, func(o string) bool { return o == src })
			delete(s.around.units, src)
		}
	}
}

// by returns the unit of each part that the patches have code of, also of those
// that the program gets with them.
func (q *search) by(patches []*link.Patch) map[*part]*unit {
	out := map[*part]*unit{}
	for _, p := range slices.Concat(q.behind...) {
		out[p] = p.unit
	}
	for _, src := range patches[0].Joined {
		p := &part{in: q.exe, unit: q.unit(src), used: true}
		if p.next = p.unit.last; q.change(src) != nil {
			p.next.file, p.next.types = q.change(src).New, q.types(0, src)
		}
		p.declared = p.next.declared
		out[p] = p.unit
	}
	return out
}

// live records what the program has now.
func (q *search) live(patches []*link.Patch, by map[*part]*unit, res *Result) {
	without := func(t layout.Types) layout.Types {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(q.carried.types)), func(n string) bool { _, ok := t[n]; return ok }) {
			return t
		}
		t = maps.Clone(t)
		maps.DeleteFunc(t, func(n, _ string) bool { return q.carried.types[n] })
		return t
	}
	for _, m := range q.mods {
		for _, p := range m.parts {
			p.types = without(p.types)
		}
		for f, t := range m.past {
			m.past[f] = without(t)
		}
	}
	for p := range by {
		p.types = layout.After(p.types, p.next.types)
		p.took()
	}
	var idle []string
	for _, p := range patches {
		res.Taken, idle = append(res.Taken, p.Moves...), append(idle, p.Idle...)
		for _, d := range p.Doubles {
			res.Doubles = append(res.Doubles, link.Double{Name: demangle([]string{d.Name})[0], Source: d.Source, Other: d.Other})
		}
		for _, r := range p.Rivals {
			res.Rivals = append(res.Rivals, link.Rival{Name: demangle([]string{r.Name})[0], Source: r.Source})
		}
	}
	res.Idle = demangle(idle)
	q.adopt(patches[0])
	exe := q.exe
	for p, u := range by {
		if exe.parts[u.Source] != nil || p.in != exe {
			continue
		}
		exe.parts[u.Source], u.edited, u.was = p, true, compiled{}
		res.New = append(res.New, NewFile{u.Source, u.like})
		q.speedUp(u)
	}
	slices.SortFunc(res.New, func(a, b NewFile) int { return strings.Compare(a.Source, b.Source) })
	// A file that is gone may come back, and is a new one then.
	for src, p := range exe.parts {
		if exe.prog.Objects[src] != nil || exe.prog.Unsure[src] != nil {
			continue
		}
		exe.past[src] = p.types
		q.around.left = append(q.around.left, p)
		delete(exe.parts, src)
		if !q.part(p.unit) {
			q.units = slices.DeleteFunc(q.units, func(u *unit) bool { return u == p.unit })
			q.drop(p.unit)
		}
	}
	mark(q.units, q.modules())
}
