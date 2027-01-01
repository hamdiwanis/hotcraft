// Package session runs a program and patches it as its sources change. When
// that isn't possible, it can take over a new build of the program.
package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/attach"
	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/private"
	"github.com/hamdiwanis/hotcraft/internal/record"
)

type unit struct {
	compdb.Entry
	key    string    // tells entries apart
	since  time.Time // when the project got this command, if that was after the build
	lib    bool      // only libraries have it, not the program itself
	deps   []string
	used   bool // the program has functions of it
	lost   bool // but its unexported ones and its static variables can't be found
	edited bool // worth a faster compile: saved before, or likely to be

	objects []string // what the project's own build makes from it
	built   []string // those of them that have been there

	last    compiled           // the latest result
	was     compiled           // what the program has instead, if that one didn't get in
	made    map[string]version // the files it was made from, or nil if they were changing
	from    map[string]version // the same for the build, or nil if that isn't known yet
	absent  []string           // where the compiler would take a new file
	scanned *obj.File          // the result that is about
	pending bool               // the program lacks a change in it
	waiting bool               // that uses something the program doesn't have yet; other saves don't wait for it
	skipped bool               // the source was missing at the last save, so nothing of it is compiled
	with    []*unit            // what was refused together with it last
	past    []compiled         // results, the latest last
	gap     *compiled          // the files and the time of the first one that was thrown away

	keep      string        // where the latest object file is, for debuggers, or ""
	optimised *compdb.Entry // how the program was built, while the unit runs without optimisation
	mistake   *CompileError // why the last compile failed, or nil

	in    *reflected // the copy that it is compiled in, or nil
	stand *unit      // the one that this is a copy of, or nil

	like string // the source whose command it was given, if it has none of its own; itself if it had one
	news bool   // the command is new
}

type Session struct {
	running
	Cmd  *exec.Cmd  // the program or a command that starts it; nil if the program ran before
	Done chan error // gets what waiting for the command returned, once the program has ended too

	// Agree, if there is one, is asked when a save can be linked, and for the
	// last time when nothing speaks against it anymore. Its error keeps the
	// save out.
	Agree func(ctx context.Context, last bool) error
	// Loner is told about a fork that has loaded a library with old code, before
	// that runs. mixed means that it doesn't go together with the program's new
	// code. It may be called at any time.
	Loner func(pid int, why error, mixed bool)

	// Strict means that a mistake in any file that isn't in the program yet
	// keeps a save out, not only one in a file of the save.
	Strict bool
	// NoInput keeps standard input from the program.
	NoInput bool

	// Rebuilds means that a refused change is not dropped: the caller builds
	// the program, or tries again with the next save.
	Rebuilds bool

	settings Settings
	Inputs   []string // more files to watch, that no compiler reads

	Ahead bool // the program was started with changes that its file lacks

	chained bool // the agent knows callers only by frame pointers

	ctx context.Context // see Until

	units   []*unit
	entries []compdb.Entry
	all     union
	others  []string // sources that aren't part of the program
	unread  unread   // sources that hotcraft can't compile
	untold  []string // why saves can't be patched that had a mistake too
	exe     *module
	names   map[uint64]string // of the program's functions, for a crash
	next    *build
	tried   *build // the one read last, also if its program is too old
	disk    *disk
	tmp     string

	moves     sync.Mutex
	traceless map[string]bool // files that were saved, and may be in the program though nothing shows it
	misplaced []string        // files that got an older text back before hotcraft came, after the build
	doubt     doubt
	suspects  []string // see Suspect

	door  *door
	visit *Visit // of the program that is or was edited; an empty one before

	foreign  map[string]string // the program's files that can't be patched, and why
	rounds   int               // of patches
	latest   int64             // when the last one was
	still    bool              // the program hasn't begun
	mistaken error             // in sources of a library that was loaded

	around around
	gaps   gaps
	proved sync.Map // by provedKey

	needs   map[uint64][]uint64    // for each function of a change what agent.Code.Uses says
	only    string                 // why only the program itself can get the change
	looked  map[*agent.Conn]string // why each fork can't
	fits    func(agent.Loaded) error
	brought brought
	since   int // how many changes there were before

	unhelped map[string]bool // reasons that Learn gave for another build

	basis   *basis // nil if the program's code is known
	learned *basis // while its results are taken over
	left    atomic.Int64

	learning atomic.Bool

	unwound map[string]bool // files that Warn was told of
	busy    []*unit         // are being compiled
	serving bool            // a library gets what is compiled already
	asked   int             // how often the latest save called Agree

	group      atomic.Pointer[Group] // of programs that run together, or nil
	guest      bool                  // what it has made is for the others too
	pchs       pchs
	clang      sync.Map // by compiler
	compilers  sync.Map // by command
	shelved    atomic.Bool
	predefined sync.Map // by the commands that ask for them
	hidden     sync.Map // sources that turned out to be C++, with their options
	faster     faster
	sped       bool               // speedUpAll did its work
	dated      map[string]*module // by path: libraries loaded later whose files have old initial values
	recent     recent
	texts      readTexts
	Notice     func(string) // told about faster compiles; may be called at any time
	// Brought is told what a library got that was just loaded, also while Patch
	// and others compile. The error can be a *Behind.
	Brought func(*Result, error, time.Duration)
	// Warn is told what may go wrong, before it can.
	Warn func(string)
}

// running is what the session knows about the process that it edits. The next one
// begins without it.
type running struct {
	Conn     *agent.Conn          // nil if the program isn't there now
	pauser   pause.Pauser         // nil if the agent stops the threads
	fallback string               // why it isn't used, once known
	libs     []*module            // those that have a part of the units
	stopped  map[*Crash]bool      // threads that wait after a crash
	early    []*Crash             // those that crashed before the last patch, until Crashed returns them
	replaced map[uint64]*replaced // by the address of the program's own copy
	resumes  map[uint64]*function // that coroutines which began before a patch go on with, by address
	calls    calls
	patched  []Function
	old      olds
	looks    looks
	objects  []object      // what debuggers know
	news     []*link.Patch // what they don't know yet
	gates    gates
	frames   []pause.Frame // of the code that was loaded
	starting []starting    // new globals that aren't set up yet
	hooks    hooks
	hookAt   uint64 // memory for what they are told
	hookSize uint64
	roomSize uint64                  // of the program's
	memo     agent.Note              // what the program knows about it
	misfit   error                   // what Learn found out while nobody listened
	unmoved  []link.Redirect         // whose loops wait for Learn
	loaded   []agent.Loaded          // all that the program has loaded, in that order
	images   map[uint64]*module      // the same by number; nil if hotcraft leaves it alone
	linked   map[agent.Loaded]linked // what those say
	strange  map[uint64]*image.Image // those that it leaves alone, once elsewhere has read them
	closed   []room                  // what libraries used that were closed
	free     []room                  // and what they left
	comers   []comer                 // libraries with files that aren't compiled yet
	held     bool                    // the program waits when it loads a library
	joined   bool                    // the program was running before
	naming   naming
}

// Result says what a save did.
type Result struct {
	Patched []string // demangled
	Moved   []string // those with loops that went over to the new code
	Added   []string
	Fresh   []string // new variables that needed code to set them up
	Kept    []string // variables that keep their value although their initial value changed
	Set     []string // variables that have their new initial value, as the program only reads them
	Old     []string // those of libraries, whose files have the old one
	Stay    []string // functions that Deoptimize had to leave as they are
	Compile time.Duration
	Sources int      // how many were compiled
	Fast    int      // how many of them with precompiled headers
	Again   int      // and how many weren't, as they had been compiled before
	Parts   []string // sources in unity files that were compiled without the others
	Whole   []string // why other unity files were compiled as a whole
	Link    time.Duration
	Load    time.Duration
	Stopped time.Duration  // how long the program stood still
	Jumps   [][2]uint64    // old function and new code
	Signals string         // why threads were paused with signals, if they were
	Forks   int            // how many processes that the program forked have the patch too
	Behind  []agent.Behind // the program's processes that don't
	Notes   []string       // about hooks and changed types
	Stays   string         // main, if its change can't take effect because it runs already
	Why     error          // it can't be moved to the new code
	funcs   []uint64       // that got new code

	Filling   []string // warnings that the memory for new code is getting full
	Libraries []string // that something was patched in
	Without   []string // libraries loaded just now that lack changes, as the program does
	Late      bool     // the program didn't wait for a library's patches
	Left      []Left   // functions that no file has any more, but may still run
	Begun     []string // coroutines: those that began before go on in their old code
	Ahead     bool     // a library has changes that the program lacks
	Away      []string // saved sources of libraries that the program hasn't loaded
	Later     []string // variables in them with another initial value now

	New     []NewFile // files that the program had nothing of until now
	Taken   []link.Move
	Idle    []string // new or changed functions that nothing in the program uses
	Unused  []string // files that were compiled, but that the program has nothing of
	Rivals  []link.Rival
	Doubles []link.Double
	Listed  []string // files that are new in the list of commands, and not used
	Dropped []string // files that aren't in it anymore, but in the program
	Options []string // why it needs a restart, with other compiler options in the list

	broken  error    // mistakes in other files than the saved ones
	reasons []string // why the saved files can't be patched, whatever changed
	carried bool     // a type changed that the program carries over
}

// CompileError is a save that doesn't compile. The program keeps running.
type CompileError struct {
	Output string
	Dir    string // where the compiler ran
	Slow   bool   // it didn't get to an end
}

func (e *CompileError) Error() string { return e.Output }

// Outdated means that a program doesn't have the latest changes of some files.
type Outdated struct {
	Files   []string
	Program string
	hidden  bool // the first one has a time from before that
}

func (e *Outdated) Error() string {
	if e.hidden {
		return fmt.Sprintf("%s was replaced after %s was built, but it has an older time, which the build may not notice; touch it and build again first", e.Files[0], e.Program)
	}
	return fmt.Sprintf("%s was changed after %s was built; build it again first", e.Files[0], e.Program)
}

// Unfit is the part of a program that isn't built for hotcraft.
type Unfit struct {
	Of int // how many files were looked at

	Optimised []string
	Options   []string // such as -O2

	// The program doesn't say which static functions and variables are from
	// these files. On macOS, the debug information does.
	Lost []string
}

// Unfit looks at the build that was started last. It returns nil if all of it
// is fit.
func (s *Session) Unfit() *Unfit {
	o := &Unfit{}
	for _, u := range s.units {
		if !u.used {
			continue
		}
		o.Of++
		if opt := u.Optimised(); opt != "" {
			o.Optimised = append(o.Optimised, u.Source)
			if !slices.Contains(o.Options, opt) {
				o.Options = append(o.Options, opt)
			}
		} else if u.lost {
			o.Lost = append(o.Lost, u.Source)
		}
	}
	if len(o.Optimised)+len(o.Lost) == 0 {
		return nil
	}
	return o
}

// build is a build of the program that hasn't been started.
type build struct {
	units   []*unit
	entries []compdb.Entry
	others  []string
	came    []*unit // whose command is new
	unread  unread
	exe     *module
	disk    *disk
	basis   *basis

	foreign map[string]string

	db     string
	read   version // of db
	from   compdb.Files
	listed map[string][]compdb.Entry

	sources []string // of the libraries
}

func tmpName() string { return fmt.Sprintf("hotcraft-%d-", os.Getpid()) }

// Prepare gets ready to run a program. If ctx ends, the compiles do too, and it
// returns the cause; so do all calls with a ctx.
func Prepare(ctx context.Context, db, exe string, settings Settings) (*Session, error) {
	return (*Group)(nil).Prepare(ctx, db, exe, settings)
}

// Prepare gets ready to run one of the programs. If that is too old, the session
// only knows what it was built from.
func (g *Group) Prepare(ctx context.Context, db, exe string, settings Settings) (*Session, error) {
	s := &Session{settings: settings, visit: &Visit{}, chained: runtime.GOOS == "darwin"}
	s.group.Store(g)
	s.Until(context.Background())
	private.Clean(dropMaps)
	var err error
	if s.tmp, err = agent.Temporary(); err != nil {
		return nil, err
	}
	if _, err := s.Read(ctx, db, exe); errors.As(err, new(*Outdated)) {
		return s, err
	} else if err != nil {
		s.Close()
		return nil, err
	}
	s.use()
	return s, nil
}

// Read gets ready to start a new build of the program. It returns how many
// sources have to be compiled, to compare saves with: that is done while the
// program runs. Results that still hold are used again. A running program
// isn't affected.
func (s *Session) Read(ctx context.Context, db, exe string) (int, error) {
	defer s.Until(ctx)()
	s.next = nil
	if s.basis != nil {
		if err := s.basis.halt(s.ctx); err != nil {
			return 0, err
		}
	}
	d, bare := openDisk(exe)
	if bare != nil {
		if d.image = image.Stripped(exe); d.image == nil {
			return 0, bare
		}
	}
	im := d.image
	if im.Static {
		return 0, fmt.Errorf("%s is statically linked, so it can't load hotcraft's agent. Link it without -static", exe)
	}
	var libs []*image.Image
	for _, path := range libraries(db, exe) {
		if lib := openLibrary(path); lib != nil {
			libs = append(libs, lib)
		}
	}
	b := &build{db: db, disk: d, exe: s.program(d), from: s.around.from.Copy()}
	if !record.Is(db) {
		b.db = compdb.Path(db)
	}
	b.read = at(b.db)
	for _, lib := range libs {
		b.sources = append(b.sources, lib.Sources()...)
	}
	entries, unknown, err := s.commands(db, b.from, im, libs)
	if err = cmp.Or(context.Cause(ctx), err); err != nil {
		return 0, err
	}
	s.settings.change(entries)
	b.unread, b.listed = unread{files: unknown}, bySource(entries)
	if there := slices.DeleteFunc(slices.Clone(entries), func(e compdb.Entry) bool { return missing(e.Source) }); len(there) > 0 {
		entries = there // the list may be older than the build
	}
	entries = append(entries, s.unlisted(b, im, libs)...)
	b.entries = entries
	in, others := members(entries, im)
	if bare != nil {
		in, others = inLibrary(entries, im), nil
	}
	have, known := map[string]*unit{}, map[string]bool{}
	for _, u := range s.units {
		have[u.key], known[u.key] = u, true
	}
	if s.tried != nil {
		for _, u := range s.tried.units {
			known[u.key] = true
		}
	}
	take := func(in []*member) {
		for _, m := range in {
			if m.take(have); !slices.Contains(b.units, m.of) {
				b.units = append(b.units, m.of)
			}
		}
	}
	take(in)
	own := len(b.units)
	for _, lib := range libs {
		take(inLibrary(entries, lib))
	}
	for i, u := range b.units {
		u.lib = i >= own
	}
	if len(b.units) == 0 && bare != nil {
		return 0, bare
	} else if len(b.units) == 0 {
		return 0, fmt.Errorf("%s wasn't built from any of the files in compile_commands.json", exe)
	}
	b.came = slices.DeleteFunc(slices.Clone(b.units), func(u *unit) bool { return known[u.key] })
	s.tried = b
	stale := slices.DeleteFunc(slices.Clone(b.units), func(u *unit) bool { return u.current() && !slices.ContainsFunc(s.suspects, u.takes) })
	if len(stale) > 0 {
		b.basis = newBasis()
		b.basis.in, b.basis.proof = in, d.proof
		b.basis.add(stale)
		b.basis.reuse(s.basis)
	}
	if len(stale) < len(b.units) {
		d.proof.kept = keep(slices.DeleteFunc(slices.Clone(b.units), func(u *unit) bool { return slices.Contains(stale, u) }), s.settings.jobs())
		defer func() {
			if b.basis == nil || s.next != b {
				d.drop()
			}
		}()
	}
	var more []string
	if b.foreign, more, err = foreign(db, append(libs, im)); err != nil {
		return 0, err
	}
	b.others = slices.DeleteFunc(append(others, more...), func(f string) bool {
		return s.ignored(f) || slices.ContainsFunc(b.units, func(u *unit) bool { return u.Source == f })
	})
	d.watch(b, s.ignored)
	d.in, d.built, d.has = in, map[string]compiled{}, map[string]bool{}
	if b.basis == nil {
		s.fill(b.exe, in, func(u *unit) (compiled, string) { return u.last, "" })
		for _, m := range in {
			d.built[m.Source], d.has[m.Source] = m.of.last, b.exe.parts[m.Source] != nil
		}
		mark(b.units, []*module{b.exe})
	} else {
		mark(b.units, nil)
		guess(in, im, s.settings.jobs())
	}
	for _, m := range s.libs {
		if fi, err := os.Stat(m.path); err == nil {
			m.built = fi.ModTime()
		}
	}
	old := &Outdated{}
	add := func(program string, files []string) {
		for _, f := range files {
			if old.Program = cmp.Or(old.Program, program); !slices.Contains(old.Files, f) {
				old.Files = append(old.Files, f)
			}
		}
	}
	add(exe, s.leftOut(db, unknown))
	add(exe, newer(unknown, b.exe.built))
	add(exe, s.late(b, in, old.Files))
	for _, m := range s.libs {
		add(m.path, m.late())
	}
	if len(old.Files) > 0 {
		f, built := old.Files[0], at(old.Program).changed
		old.hidden = at(f).changed <= built && touched(f) > built
		return 0, old
	}
	if ctx.Err() != nil {
		return 0, context.Cause(ctx)
	}
	s.next = b
	return len(stale), nil
}

// program describes a program that wasn't patched. Addresses are as linked.
func (s *Session) program(d *disk) *module {
	m := newModule(d.path, d.image)
	m.proof = d.proof
	m.built = time.Unix(0, d.version.changed)
	m.prog.TLSBase, m.prog.Lasting = uint64(d.image.TPOff), true
	m.prog.Globals = m.known(d.image.Globals)
	return m
}

// Saved returns the files of the build read last that changed after a time, without what that wrote.
func (s *Session) Saved(after time.Time) []string {
	units, unread, foreign := s.units, s.unread.files, s.foreign
	if b := s.tried; b != nil {
		units, unread, foreign = b.units, b.unread.files, b.foreign
	}
	return s.savedBut(units, append(slices.Clone(unread), slices.Sorted(maps.Keys(foreign))...), after)
}

func (s *Session) savedBut(units []*unit, more []string, after time.Time) []string {
	return slices.DeleteFunc(s.savedOf(units, more, after), func(f string) bool { return !slices.Contains(more, f) && written(units, f) })
}

// Coming returns the files of the build that Read has read.
func (s *Session) Coming() []string {
	if s.next == nil {
		return nil
	}
	files := append(slices.Clone(s.next.unread.files), slices.Collect(maps.Keys(s.next.foreign))...)
	for _, u := range s.next.units {
		files = append(files, u.files()...)
	}
	return files
}

// ComingSince returns those that changed after a time, without what that build wrote.
func (s *Session) ComingSince(t time.Time) []string {
	b := s.next
	if b == nil {
		return nil
	}
	more := append(slices.Clone(b.unread.files), slices.Sorted(maps.Keys(b.foreign))...)
	return s.savedBut(b.units, more, t.Add(-coarse/2)) // what the build writes first can have a time from before it
}

// Unmade returns the files that were saved during earlier builds, and that something is
// made from which no build made again after that. It is unsure about
// files if nobody knows what is made from them.
func (s *Session) Unmade(earlier [][2]time.Time) (old, unsure []string) {
	b := s.next
	if b == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, t := range earlier {
		for _, f := range s.savedBut(b.units, nil, t[0]) {
			if seen[f] || savedAfter(f, t[1].Add(coarse)) {
				continue
			}
			seen[f] = true
			for _, u := range b.units {
				if !u.takes(f) {
					continue
				}
				if len(u.objects) == 0 {
					unsure = append(unsure, f)
				}
				if slices.ContainsFunc(u.objects, func(o string) bool {
					fi, err := os.Stat(o)
					return err == nil && fi.ModTime().Before(t[1])
				}) {
					old = append(old, f)
				}
			}
		}
	}
	return old, unsure
}

// Suspect has Read compile what is made from these files, to compare that with the
// program, also if it knows the result.
func (s *Session) Suspect(files []string) { s.suspects = files }

// Vanished returns those sources that are missing, though the new program or a library has
// them: they were deleted or renamed after the build compiled them.
func (s *Session) Vanished(files []string) []string {
	b := s.next
	if b == nil || b.exe == nil {
		return nil
	}
	return slices.DeleteFunc(files, func(f string) bool {
		return compdb.Dialect(f) == "" || !missing(f) || !b.exe.im.Describes(f) && !slices.Contains(b.sources, f)
	})
}

// Relisted returns the sources that the build compiled before it was another command:
// the list was written later, or a file with options.
func (s *Session) Relisted(began time.Time) (out []string) {
	b := s.next
	if b == nil || record.Is(b.db) {
		return nil
	}
	for _, u := range b.came {
		o := at(u.Made())
		late := func(f string) bool { return at(f).changed > max(began.UnixNano(), o.changed) }
		if o != (version{}) && slices.ContainsFunc(append(slices.Clone(u.From), b.db), late) {
			out = append(out, u.Source)
		}
	}
	return out
}

// Hurried returns the sources with another command that the build compiled after the list
// was written, if that was during the build: it may have read the list before.
func (s *Session) Hurried(began time.Time) (out []string) {
	b := s.next
	if b == nil || record.Is(b.db) {
		return nil
	}
	old := s.Relisted(began)
	for _, u := range b.came {
		late := func(f string) bool { return at(f).changed > began.Add(-coarse).UnixNano() }
		if !slices.Contains(old, u.Source) && slices.ContainsFunc(append(slices.Clone(u.From), b.db), late) {
			out = append(out, u.Source)
		}
	}
	return out
}

func (s *Session) savedOf(units []*unit, more []string, after time.Time) []string {
	var out []string
	seen := map[string]bool{}
	add := func(f string, there bool) { // when Read looked
		if !seen[f] && (savedAfter(f, after) || there && missing(f)) && !s.ignored(f) {
			out = append(out, f)
		}
		seen[f] = true
	}
	for _, u := range units {
		under := func(f string) bool { return strings.HasPrefix(f, u.Dir+string(filepath.Separator)) }
		for _, f := range u.files() {
			if !under(f) || under(u.Source) {
				add(f, f != u.Source)
			}
		}
	}
	for _, f := range slices.Concat(more, s.Inputs) {
		add(f, false)
	}
	return out
}

func savedAfter(file string, t time.Time) bool {
	then := t.UnixNano()
	return at(file).changed > then || touched(file) > then && !texts.kept(file, then)
}

// longAgo is the time of an object file that the next build has to make again.
// For some makefiles (.SECONDARY), one that is gone is no reason to do that.
var longAgo = time.Unix(1, 0)

// madeAt returns when the build made an object file, if it is still good.
func madeAt(object string) (time.Time, bool) {
	fi, err := os.Stat(object)
	if err != nil || fi.ModTime().Equal(longAgo) {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// Refused deletes those of the discarded object files that a build didn't make
// again, as its tool doesn't look at times, and reports whether there are any.
func Refused(discarded []string) bool {
	some := false
	for _, o := range discarded {
		if fi, err := os.Stat(o); err == nil && fi.ModTime().Equal(longAgo) {
			some = os.Remove(o) == nil || some
		}
	}
	return some
}

// Discard has the project's own build make again what it made from these files.
// Many build tools only look whether an object file is newer than its source. It
// is, but without the change, if the source was saved during its compile. And
// make on macOS doesn't see a save in the same second. It returns the object
// files, and those that something else may still be made from, which it doesn't
// know.
//
// A build may not know at all that a file with compiler options was changed.
func (s *Session) Discard(files []string) (discarded, left []string) {
	again := func(made string) {
		if os.Chtimes(made, longAgo, longAgo) == nil {
			discarded = append(discarded, made)
		} else {
			os.Remove(made)
		}
	}
	n := &s.around
	n.built = append(n.built, s.relist()...)
	now := n.listed
	if n.fresh != nil {
		now = bySource(n.fresh)
	}
	for src, was := range n.first {
		if slices.ContainsFunc(now[src], func(e compdb.Entry) bool { return !same(e, was) }) {
			for _, o := range objects(now[src]) {
				again(o)
			}
		}
	}
	units := s.units
	if s.tried != nil {
		units = slices.Concat(units, s.tried.units)
	}
	for _, u := range units {
		u.built = nil // what is gone now isn't so because somebody cleaned the build
		in := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return !u.takes(f) })
		if len(in) == 0 && !u.redirected() {
			continue
		}
		for _, o := range u.objects {
			again(o)
		}
		if u.PCHMade != "" {
			again(u.PCHMade)
		}
		if len(u.objects) == 0 || u.Modular || u.PCH != "" && u.PCHMade == "" {
			left = append(left, in...)
		}
	}
	return discarded, left
}

// doubt is about files that were saved while the build compiled them, maybe.
// Their object files have to show it.
type doubt struct {
	files map[string]bool
	known map[string]string // those that were looked at
	began time.Time         // the build; others may have been saved since
	other map[string]bool   // sources that it may have compiled with an earlier command
}

func (d doubt) of(f string) bool { return d.files[f] || d.late(f) }

// late reports whether nobody has noticed yet that a file was saved.
func (d doubt) late(f string) bool {
	_, known := d.known[f]
	return !known && !d.files[f] && !d.began.IsZero() && savedAfter(f, d.began)
}

// Doubt takes note of such files, before the new program starts. Of all others but
// the known ones, only a compile shows that the program has them.
func (s *Session) Doubt(files map[string]bool, known map[string]string, began time.Time, other map[string]bool) {
	files = maps.Clone(files)
	maps.Copy(files, other)
	s.doubt = doubt{files, known, began, other}
	t := s.basis
	if s.next != nil {
		t = s.next.basis
	}
	if t == nil {
		return
	}
	for f := range files {
		if !t.known(f) {
			t.read(f)
		}
	}
}

// Lacking returns those of them that the build has an earlier text of.
func (s *Session) Lacking() []string {
	s.moves.Lock()
	defer s.moves.Unlock()
	return append(slices.DeleteFunc(slices.Clone(s.misplaced), func(f string) bool { return !s.doubt.of(f) }), s.around.missed...)
}

// use makes the build that was read the current one.
func (s *Session) use() {
	gone := s.units
	n := s.next
	s.around.settle(n)
	if s.basis != nil {
		s.basis.close()
	}
	s.disk.drop()
	s.basis = n.basis
	s.units, s.entries, s.others, s.unread, s.foreign, s.exe, s.disk = n.units, n.entries, n.others, n.unread, n.foreign, n.exe, n.disk
	s.next, s.tried, s.untold, s.traceless = nil, nil, nil, nil
	for _, u := range s.units {
		u.pending, u.waiting, u.news, u.with, u.was, u.since = false, false, false, nil, compiled{}, time.Time{}
		if u.from = u.last.made; s.basis != nil && slices.Contains(s.basis.units, u) {
			u.from = nil
		}
	}
	for _, u := range gone {
		if !slices.Contains(s.units, u) {
			s.drop(u)
		}
	}
	s.survey()
}

// live returns the latest result that the program can have.
func (u *unit) live() compiled {
	if u.was.file != nil {
		return u.was
	}
	return u.last
}

func (u *unit) files() []string { return append([]string{u.Source}, u.deps...) }

// version tells two contents of a file apart.
type version struct{ size, changed int64 }

func versions(files []string) map[string]version {
	out := map[string]version{}
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			out[f] = version{fi.Size(), fi.ModTime().UnixNano()}
		} else {
			out[f] = version{}
		}
	}
	return out
}

// unchanged returns the versions of the files that a compile used, or nil if one
// may have changed since before.
func unchanged(files []string, before map[string]version, began time.Time) map[string]version {
	made := versions(files)
	for f, v := range made {
		// A header that is new here must be older than the compile.
		if was, ok := before[f]; ok && was != v || !ok && max(v.changed, touched(f)) > began.Add(-50*time.Millisecond).UnixNano() {
			return nil
		}
	}
	return made
}

// current reports whether the latest result is what a compile would give now.
func (u *unit) current() bool {
	return u.made != nil && maps.Equal(u.made, versions(slices.Collect(maps.Keys(u.made))))
}

// takes reports whether a unit is made from a file, also if only the compiler said so
// and the next result is still to come.
func (u *unit) takes(file string) bool {
	_, made := u.made[file]
	_, from := u.from[file]
	return made || from || slices.Contains(u.files(), file)
}

// redirected reports whether the compiler finds other headers now than during the
// build. Many build tools don't see that one is gone, or that it hides another.
func (u *unit) redirected() bool {
	if slices.ContainsFunc(u.deps, missing) {
		return true
	}
	other := func(a, b map[string]version) bool {
		return slices.ContainsFunc(slices.Collect(maps.Keys(a)), func(f string) bool { _, ok := b[f]; return !ok })
	}
	return u.from != nil && u.made != nil && (other(u.from, u.made) || other(u.made, u.from))
}

// saved returns when the newest file changed that the latest result was made from.
func (u *unit) saved() (t time.Time) {
	if u.made == nil {
		return time.Now()
	}
	for _, v := range u.made {
		if c := time.Unix(0, v.changed); v.changed != 0 && c.After(t) {
			t = c
		}
	}
	return t
}

// Outdated reports whether a file was compiled last in another version than it has.
func (s *Session) Outdated(file string) bool {
	now := versions([]string{file})[file]
	return slices.ContainsFunc(s.units, func(u *unit) bool {
		was, ok := u.made[file]
		return ok && was != now || u.skipped && u.Source == file && now != (version{})
	})
}

// Clean removes the temporary files of this run.
func Clean() {
	for _, d := range private.Held() {
		dropMaps(d)
		private.Remove(d)
	}
}

// Redirect makes old functions jump to new code. It returns how long the
// program stood still.
func (s *Session) Redirect(pairs [][2]uint64) (time.Duration, error) {
	if err := s.unwatch(); err != nil {
		return 0, err
	}
	return s.jump(pairs, nil, nil)
}

func (s *Session) Close() {
	if s.basis != nil {
		s.basis.close()
	}
	s.disk.drop()
	g := s.group.Load()
	if s.guest {
		s.Leave()
		g.keep(s.tmp)
		return
	}
	if s.quick().stop != nil {
		s.quick().stop()
		s.quick().wg.Wait()
	}
	s.Leave()
	if s.door != nil {
		s.door.l.Close()
	}
	private.Remove(s.tmp)
	g.clean()
}

// Leave lets go of the program.
func (s *Session) Leave() {
	if s.pauser != nil {
		s.pauser.Close()
	}
	if s.Conn != nil {
		s.Conn.Forks.Close()
		s.Conn.Close()
	}
	s.unname()
	s.running = running{}
	if s.basis != nil {
		s.basis.early, s.basis.crashed = nil, nil
	}
}

// Preload names the variable that has the agent loaded.
func Preload() string {
	if runtime.GOOS == "darwin" {
		return "DYLD_INSERT_LIBRARIES"
	}
	return "LD_PRELOAD"
}

// preloaded adds the agent to what the person preloads. Its constructor has to
// run after theirs: Linux begins at the end of the list, macOS at the start.
func preloaded(agent string) string {
	if own := os.Getenv(Preload()); own != "" && runtime.GOOS == "darwin" {
		return Preload() + "=" + own + ":" + agent
	}
	return record.Join(Preload(), agent)
}

// ErrEnded means that the program ended before hotcraft could connect to it.
// Done has the reason.
var ErrEnded = errors.New("the program ended at once")

// Start runs the program with the agent preloaded: the build read last. If that
// was started before, it starts again as it was built, without the patches. The
// one before must have ended. If Start fails, the program isn't running.
// ErrEnded means that it ran and ended at once.
//
// If args is a command that starts the program, Start doesn't wait for that:
// then Visits has each start of the program, for Enter.
func (s *Session) Start(ctx context.Context, args []string) error {
	defer s.Until(ctx)()
	s.Leave()
	if s.next != nil {
		s.use()
	}
	return s.launch(args, false)
}

// ready starts what goes on in the background while the program runs.
func (s *Session) ready() {
	if s.basis != nil {
		s.explore()
	} else {
		s.speedUpAll()
	}
}

// launch runs the program and connects to it. If held is true, it waits
// before its own code runs.
func (s *Session) launch(args []string, held bool) error {
	lib, err := agent.Library(s.ctx)
	if err != nil {
		return err
	}
	if lib, err = agent.Preload(lib, s.tmp); err != nil {
		return err
	}
	exe, err := os.Stat(s.disk.path)
	if err != nil {
		return err
	}
	if (version{exe.Size(), exe.ModTime().UnixNano()}) != s.disk.version {
		return ErrRebuilt
	}
	command, err := os.Stat(args[0])
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.tmp, "s") // what an earlier start has left behind doesn't find this door
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "s")
	if s.door, err = openDoor(path, s.disk.path, agent.FileOf(exe), s.settings.Children || !os.SameFile(command, exe), s.settings.Children); err != nil {
		return err
	}
	s.Cmd = exec.Command(args[0], args[1:]...)
	s.Cmd.Stdin, s.Cmd.Stdout, s.Cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if s.NoInput {
		s.Cmd.Stdin = nil
	}
	// AddressSanitizer insists on being first, but the agent replaces nothing.
	s.Cmd.Env = append(os.Environ(), "HOTCRAFT_SOCKET="+path, preloaded(lib), record.Join("ASAN_OPTIONS", "verify_asan_link_order=0"))
	if held {
		s.Cmd.Env = append(s.Cmd.Env, "HOTCRAFT_HOLD=1")
	}
	if err := s.Cmd.Start(); err != nil {
		s.door.l.Close()
		return err
	}
	cmd, door, done := s.Cmd, s.door, make(chan error, 1)
	s.Done = done
	ended := make(chan struct{})
	go func() {
		err := pause.Wait(cmd)
		door.close(err == nil)
		done <- err
		close(ended)
	}()
	if !os.SameFile(command, exe) {
		return nil
	}
	err = errors.New("the program didn't load hotcraft's agent (is it signed with the hardened runtime?)")
	select {
	case v := <-door.in:
		if held {
			err = s.connect(v)
		} else {
			err = s.Enter(v)
		}
	case <-ended:
	case <-s.ctx.Done():
	case <-time.After(10 * time.Second):
	}
	if err != nil {
		wait := 200 * time.Millisecond
		if s.ctx.Err() != nil {
			cmd.Process.Signal(syscall.SIGTERM)
			wait = 3 * time.Second
		}
		select {
		case <-ended:
			err = ErrEnded
		case <-time.After(wait):
			cmd.Process.Kill()
			<-ended
		}
		return cmp.Or(context.Cause(s.ctx), err)
	}
	return nil
}

// Visits gets each start of the program by the command that Start ran.
func (s *Session) Visits() <-chan *Visit {
	if s.door == nil {
		return nil
	}
	return s.door.in
}

// Enter begins to edit a program that has just started. It has none of the
// patches; the next Patch brings them back. If it is New, it must have been
// read before.
func (s *Session) Enter(v *Visit) error {
	s.Leave()
	if v.New {
		s.visit = v
		if s.next == nil || s.next.disk.version != (version{int64(v.k.Size), int64(v.k.Changed)}) {
			v.Refuse()
			return ErrRebuilt
		}
		s.use()
		s.door.mu.Lock()
		s.door.exe = v.k.File
		s.door.mu.Unlock()
	} else if s.exe.prog.Lookup != nil {
		s.unpatch()
	}
	err := s.connect(v)
	if err == nil {
		err = s.begun()
	}
	if err != nil {
		s.Leave()
		return cmp.Or(context.Cause(s.ctx), err)
	}
	return nil
}

// connect answers the program that has just started.
func (s *Session) connect(v *Visit) error {
	s.visit = v
	if err := v.known(); err != nil {
		v.Refuse()
		return err
	}
	defer context.AfterFunc(s.ctx, v.Refuse)()
	if v.conn == nil {
		if err := v.let(true); err != nil {
			return err
		}
	}
	if s.Loner != nil {
		v.forks.Tell(s.Loner)
	}
	return s.connected(v.conn, nil)
}

// Further gets other instances of the program that the command started while the
// first one runs. Each is for a Twin, to Adopt. They have to wait until the
// program's code is known.
func (s *Session) Further() <-chan *Visit {
	if s.door == nil || s.basis != nil {
		return nil
	}
	return s.door.more
}

// Adopt begins to edit an instance that another session has met.
func (s *Session) Adopt(ctx context.Context, v *Visit) error {
	defer s.Until(ctx)()
	if s.disk.version != (version{int64(v.k.Size), int64(v.k.Changed)}) {
		return ErrRebuilt
	}
	s.Done = make(chan error, 1)
	go func(done chan error) {
		<-v.over
		done <- nil
	}(s.Done)
	err := s.connect(v)
	if err == nil {
		err = s.begun()
	}
	if err != nil {
		s.Leave()
		return cmp.Or(context.Cause(s.ctx), err)
	}
	return nil
}

// begun gets ready for saves once the program runs.
func (s *Session) begun() error {
	err := s.equip()
	if err == nil {
		err = s.Conn.Begun()
	}
	if err := started(err); err != nil {
		return err
	}
	s.ready()
	return nil
}

// Over is closed when the program has ended that a command started. The command
// may go on for long before Done.
func (s *Session) Over() <-chan struct{} {
	if s.guest || s.Cmd != nil && s.visit.pid == s.Cmd.Process.Pid && !s.door.pass {
		return nil
	}
	return s.visit.over
}

// Ended reports whether the program that was entered last has ended.
func (s *Session) Ended() bool { return len(s.Done) > 0 || s.visit.ended() }

// Lose is for a program that was killed, but that a debugger still holds.
func (s *Session) Lose() {
	select {
	case s.Done <- pause.ErrHeld:
	default:
	}
}

// Signal sends a signal to the program, and to the command that started it.
func (s *Session) Signal(sig os.Signal) {
	s.Cmd.Process.Signal(sig)
	if s.door == nil || !s.door.whole {
		return
	}
	for _, v := range s.door.running() {
		v.proc.Signal(sig)
	}
}

func (s *Session) speedUpAll() {
	if mode := os.Getenv("HOTCRAFT_FAST"); mode != "off" && !s.sped { // both are for tests
		s.sped = true
		if s.quick().next == nil {
			s.startFaster()
			s.quick().all = mode == "all"
		}
		s.speedUpFirst(mode == "all")
	}
}

// Attach takes over the program that was read, which is running already. When
// the session is closed, it goes on with the code it has then.
func (s *Session) Attach(ctx context.Context, t *attach.Target) error {
	defer s.Until(ctx)()
	lib, err := agent.LateLibrary(ctx)
	if err != nil {
		return err
	}
	s.Done = make(chan error, 1)
	go func() {
		t.Wait()
		s.Done <- nil
	}()
	c, err := t.Load(ctx, lib)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { c.Cut(context.Cause(ctx)) })()
	c.Follow(signals())
	s.joined = true
	var patched []agent.Edited
	if t.Note != nil {
		patched = t.Note.Libraries
	}
	if err := s.connected(c, patched); err != nil {
		return err
	}
	return s.begun()
}

// connected gets to know a program, of which another hcc has patched these
// libraries.
func (s *Session) connected(c *agent.Conn, patched []agent.Edited) error {
	s.Conn, s.memo = c, agent.Note{PID: os.Getpid(), At: time.Now(), Libraries: patched}
	s.connections()
	p := s.exe.prog
	p.Page = c.Page
	s.firstRoom(c)
	s.exe.slide(c.Slide)
	if runtime.GOOS == "linux" {
		c.Thread() // so that each request can soon see whether the thread is restricted
	}
	return started(s.steady(func() error { return nil }))
}

// started leaves out that the program restricts its own system calls. It can
// run, and each save says that.
func started(err error) error {
	if errors.Is(err, agent.ErrRestricted) {
		return nil
	}
	return err
}

// connections lets the linker ask the program about its symbols.
func (s *Session) connections() {
	p := s.exe.prog
	p.Lookup = func(name string) (uint64, error) {
		if at := s.descriptor(name); at != 0 {
			return s.exe.need(at, nil)
		}
		return s.exe.need(s.Conn.Dlsym(name))
	}
	p.Thread = func(name string) (uint64, uint64, error) { return s.thread(s.exe, name) }
	p.Another = func(name string, gone bool) (string, error) { return s.another(s.exe, name, gone) }
	s.house(s.exe)
}

func signals() bool { return os.Getenv("HOTCRAFT_PAUSE") == "signals" } // for tests

// equip prepares for hooks and for pausing the program's threads.
func (s *Session) equip() error {
	if runtime.GOOS == "linux" {
		tid, err := s.Conn.Thread()
		if err != nil {
			return err
		}
		if signals() {
			s.fallback = "HOTCRAFT_PAUSE=signals"
		} else if s.pauser = pause.New(int(s.Conn.PID), tid); s.pauser == nil {
			s.fallback = "this kernel has no pidfd_open"
		} else {
			s.pauser.Learn(s.frames)
		}
	}
	if err := s.mark(true, nil, false); err != nil {
		return err
	}
	if err := s.arm(); err != nil && !errors.Is(err, agent.ErrClosed) {
		return err
	}
	return s.hold()
}

type compiled struct {
	file  *obj.File
	types layout.Types
	deps  []string
	fast  bool
	made  map[string]version // the files it was made from
	debug *keptFile          // if it may be patched in

	globals  map[string]layout.Global // if one function sets them all up
	declared *decl.View

	all    []string // deps, and the system's headers
	object []byte
	by     *fast     // the faster compile that it's from
	copy   string    // of the source, which that one had
	part   []string  // of a unity file, the only sources that were compiled; nil if all were
	whole  string    // why all of them were
	again  bool      // it's the result of an earlier compile
	kept   bool      // by an earlier hcc
	since  time.Time // as in unit
	began  time.Time // its compile
}

// compile returns the results and errors of the units.
func (s *Session) compile(units []*unit) ([]compiled, []error) {
	return s.compileWhile(units, func(done <-chan struct{}) { <-done })
}

// compileWhile leaves the units alone until meanwhile returns, which it must not
// do before done is closed.
func (s *Session) compileWhile(units []*unit, meanwhile func(done <-chan struct{})) ([]compiled, []error) {
	s.shared().again()
	ctx := s.ctx
	out := make([]compiled, len(units))
	errs := make([]error, len(units))
	take := make([]func(), len(units))
	sem := make(chan struct{}, s.settings.jobs())
	var wg sync.WaitGroup
	for i, u := range units {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if u.current() && (u.keep == "" || !missing(u.keep)) {
				out[i] = u.last
				return
			}
			sem <- struct{}{}
			defer func() { <-sem }()
			if errs[i] = context.Cause(ctx); errs[i] == nil {
				out[i], take[i], errs[i] = s.attempt(ctx, u)
				if errs[i] == nil && out[i].made == nil { // a header that is new here may have been saved meanwhile
					out[i], take[i], errs[i] = s.attempt(ctx, u, out[i].deps...)
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		wg.Wait()
	}()
	was := s.busy
	s.busy = units
	meanwhile(done)
	s.busy = was
	for _, f := range take {
		if f != nil {
			f()
		}
	}
	s.thin(maxPast)
	return out, errs
}

// Sources can share a header or module with a mistake.
func join(errs []error) error {
	seen := map[string]bool{}
	return errors.Join(slices.DeleteFunc(slices.Clone(errs), func(e error) bool {
		if e == nil || seen[e.Error()] {
			return true
		}
		seen[e.Error()] = true
		return false
	})...)
}

func (s *Session) compileOne(u *unit) (compiled, error) {
	c, take, err := s.attempt(s.ctx, u)
	take()
	return c, err
}

// attempt compiles a unit and leaves it as it is. take gives it the result. more
// are files that it uses as well.
func (s *Session) attempt(ctx context.Context, u *unit, more ...string) (c compiled, take func(), err error) {
	if u.pending && u.current() {
		return u.last, func() {}, nil
	}
	began, before := time.Now(), versions(append(u.files(), more...))
	keep := u.keep
	if keep != "" {
		keep += ".new"
	}
	defer func() {
		if err != nil {
			os.Remove(keep)
			take = func() {
				if ctx.Err() == nil {
					u.made = nil
					u.judge(err)
				}
			}
			return
		}
		object := c.object
		c.object = nil
		made := unchanged(append([]string{u.Source}, c.deps...), before, began)
		c.began = began
		if c.made = made; made != nil && !c.again && c.part == nil {
			s.store(u, c, object, began, false)
		}
		take = func() {
			if keep != "" && c.file.Path == keep && os.Rename(keep, u.keep) == nil {
				c.file.Path = u.keep
			}
			u.judge(nil)
			if u.was.file == nil {
				u.was = u.last
			}
			if u.deps, u.last, u.made = c.deps, c, made; made != nil {
				u.remember(c)
			}
		}
	}()
	if c, ok := s.recall(u, keep); ok {
		return c, nil, nil
	}
	c, err = s.group.Load().compile(ctx, s, u, keep, func() (compiled, error) { return s.compileAny(ctx, u, keep) })
	return c, nil, err
}

// compileAny compiles a unit, the fast way if it can.
func (s *Session) compileAny(ctx context.Context, u *unit, keep string) (c compiled, err error) {
	part, ok, err := s.compilePart(ctx, u, keep)
	if ok {
		return part, err
	}
	defer func() { c.whole = part.whole }()
	if f, src := s.usable(u); f != nil {
		s.show(ctx, u)
		if c, err = s.compileWith(ctx, u, f, src, keep); err == nil || ctx.Err() != nil {
			return c, err
		} else if hung(err) {
			s.forget(u, f)
			return c, err
		}
		// Most likely a mistake in the source, and the normal compile fails
		// too. If it doesn't, the fast one isn't good for this file.
		defer func() {
			if err == nil {
				s.forget(u, f)
			}
		}()
	}
	return s.compileWith(ctx, u, nil, "", keep)
}

// show tells how a unit is compiled. An older version of it can't be compiled again.
func (s *Session) show(ctx context.Context, u *unit) {
	if s.settings.Compiling == nil || u.in != nil {
		return
	}
	clang, err := s.isClang(ctx, &u.Entry)
	if more, merr := s.more(ctx, &u.Entry); err == nil && merr == nil {
		s.settings.Compiling(u.Alone(clang, more...))
	}
}

// compileWith compiles a unit, the fast way if f isn't nil. src is the source
// then. The object file is moved to keep, or deleted if that is "".
func (s *Session) compileWith(ctx context.Context, u *unit, f *fast, src, keep string) (c compiled, err error) {
	once := func() {
		var dir string
		dir, err = s.within("o", func(dir string) (err error) {
			c, err = s.compileIn(ctx, dir, u, f, src, keep)
			return err
		})
		os.RemoveAll(dir)
	}
	once()
	left := func(cxx bool) bool { return len(u.AllTypes(nil, false, cxx)) == 0 }
	if err == nil && c.types[layout.Cxx] != "" && left(s.hidesCxx(u)) && !left(true) {
		s.hidden.Store([2]string{u.Source, u.Options()}, true)
		once()
	}
	return c, err
}

// hidesCxx reports whether a source was compiled as C++ though its command
// doesn't say so.
func (s *Session) hidesCxx(u *unit) bool {
	_, ok := s.hidden.Load([2]string{u.Source, u.Options()})
	return ok
}

func (s *Session) compileIn(ctx context.Context, dir string, u *unit, f *fast, src, keep string) (c compiled, err error) {
	defer func() { err = s.complete(ctx, &c, u, err) }()
	if u.in != nil {
		defer func() { c.deps, c.all = u.in.names(c.deps), u.in.names(c.all) }()
	}
	o, deps := filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d")
	args := u.Command(o, deps)
	if f != nil {
		rest := filepath.Join(dir, filepath.Base(u.Source))
		if err := os.WriteFile(rest, []byte(u.Rest(src, f.preamble)), 0o600); err != nil {
			return c, err
		}
		args, c.copy = u.CommandWith(f.header, rest, o, deps, f.clang), rest
	} else {
		var p *pch
		if args, p, err = s.withHeader(ctx, u, args); err != nil {
			return c, err
		}
		defer s.shared().release(p)
		if p != nil {
			defer func() { c.deps, c.all = merge(c.deps, p.deps), append(c.all, p.all...) }()
		}
		var uses []used
		if args, uses, err = s.withModules(ctx, &u.Entry, args, dir); err != nil {
			return c, err
		}
		defer s.releaseAll(uses)
		defer func() {
			for _, m := range uses {
				c.deps = merge(c.deps, m.deps)
			}
		}()
		s.show(ctx, u)
	}
	clang, err := s.isClang(ctx, &u.Entry)
	if err != nil {
		return c, err
	}
	if err := s.compiler(ctx, &u.Entry, u.AllTypes(args, clang, s.hidesCxx(u))); errors.Is(err, errSlow) {
		return c, s.tooSlow(u.Source, u.Dir)
	} else if err != nil {
		return c, err
	}
	if c.deps, c.all, err = s.deps(deps, &u.Entry); err != nil {
		return c, err
	}
	if f != nil {
		if why := cmp.Or(s.astray(&u.Entry, append(slices.Clone(c.all), u.Source)), s.vague(u, f, c.deps)); why != "" {
			return c, astray(why)
		}
		c.deps, c.all = merge(c.deps, f.deps), append(append(c.all, u.Source), f.all...)
	}
	return s.read(c, o, u, f, keep)
}

func (s *Session) complete(ctx context.Context, c *compiled, u *unit, err error) error {
	if err != nil {
		return err
	}
	c.file.Made = u.counted(c.file.Made, append(slices.Clone(c.all), u.Source)) // with all headers
	if u.optimised != nil {
		return nil
	}
	return s.sameMacros(ctx, &u.Entry, c.deps)
}

// read reads the object file that a compile made, the fast way if f isn't nil.
func (s *Session) read(c compiled, o string, u *unit, f *fast, keep string) (_ compiled, err error) {
	c.object, _ = os.ReadFile(o)
	var wg sync.WaitGroup
	var terr error
	var lambdas layout.Lambdas
	var made []obj.Made
	var places map[string]obj.Place
	var inlined map[string][]obj.Place
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.types, lambdas, made, terr = layout.ReadAll(o, u.text)
	}()
	go func() {
		defer wg.Done()
		places, inlined, _ = layout.Places(o) // without them, only "what ran?" has less to say
	}()
	c.file, err = u.open(o)
	wg.Wait()
	if err == nil {
		c.file.Root, c.file.Copy = u.Root, [2]string{c.copy, u.Name()}
	}
	if err == nil && u.Optimised() == "" && c.file.Merged() {
		c.globals, err = layout.Globals(o)
	}
	if err == nil && offer(o, keep) {
		c.file.Path = keep
	} else if err == nil {
		c.file.Sections = nil
	}
	if err == nil && keep != "" {
		c.debug = keepFile(o, s.tmp)
	}
	if err = errors.Join(err, terr); err == nil {
		c.file.Lambdas, c.file.Places, c.file.Inlined = lambdas, places, inlined
		files := c.deps
		if !slices.Contains(files, u.Source) { // with a precompiled header
			files = append(slices.Clone(files), u.Source)
		}
		c.declared = s.declared(u, files)
		c.file.Declared = c.declared
		c.file.Made = made
	}
	if err == nil && f != nil {
		c.fast, c.by = true, f
		c.file.Equate(f.pairs)
		for n, l := range f.missing {
			if _, ok := c.types[n]; !ok {
				c.types[n] = l
			}
		}
	}
	if err == nil {
		c.types.Sure(c.file.Does)
	}
	return c, err
}

// offer gives debuggers an object file at a path that they are told.
func offer(object, path string) bool {
	return path != "" && (os.Remove(path) == nil || missing(path)) && os.Link(object, path) == nil
}

func merge(a, b []string) []string {
	for _, d := range b {
		if !slices.Contains(a, d) {
			a = append(a, d)
		}
	}
	return a
}

func (u *unit) open(object string) (*obj.File, error) {
	if u.Optimised() != "" || u.optimised != nil || u.Exact {
		return obj.OpenOptimised(object)
	}
	return obj.Open(object)
}

// deps reads a header list, without hotcraft's own files. The first result is
// without the system's headers too.
func (s *Session) deps(path string, e *compdb.Entry) (watch, all []string, err error) {
	listed := compdb.Deps(path, e.Dir)
	if len(listed) == 0 {
		return nil, nil, fmt.Errorf("the compiler didn't list the headers of %s, so hcc can't tell when one of them changes", filepath.Base(e.Source))
	}
	ours := filepath.Join(filepath.Dir(s.tmp), tmpName()) // of all programs in the group
	all, binaries := slices.DeleteFunc(listed, func(d string) bool {
		return (strings.HasPrefix(d, s.tmp+"/") || strings.HasPrefix(d, ours)) && (e.Root == "" || !strings.HasPrefix(d, e.Root+"/"))
	}), e.Binaries()
	return append(e.Watch(slices.Clone(all)), binaries...), append(all, binaries...), nil
}

// Files lists the files whose change matters.
func (s *Session) Files() []string { return append(s.compiled(), s.Inputs...) }

// Compiles reports whether a file is part of the program as it is, not only
// something that other files are generated from.
func (s *Session) Compiles(file string) bool { return slices.Contains(s.compiled(), file) }

func (s *Session) compiled() []string {
	seen := map[string]bool{}
	var out []string
	add := func(files []string) {
		for _, d := range files {
			if !seen[d] {
				seen[d] = true
				if !s.ignored(d) {
					out = append(out, d)
				}
			}
		}
	}
	add(slices.Sorted(maps.Keys(s.foreign)))
	add(s.all.of(s.units))
	add(s.unread.files)
	add(slices.Sorted(maps.Keys(s.around.arrived)))
	for _, u := range s.units {
		add(slices.Sorted(maps.Keys(u.was.made)))
	}
	return out
}

// Restore makes the session's folder again if somebody has deleted it.
func (s *Session) Restore() error { return private.Restore(s.tmp) }

// folder makes one for some of a session's temporary files.
func folder(tmp, name string) (string, error) {
	if err := private.Restore(tmp); err != nil {
		return "", err
	}
	return os.MkdirTemp(tmp, name)
}

// within does work in a folder, again if somebody deletes that meanwhile. If
// it fails, the folder is gone.
func (s *Session) within(name string, work func(dir string) error) (dir string, err error) {
	for range 3 {
		if dir, err = folder(s.tmp, name); err == nil {
			err = work(dir)
		}
		if err == nil || !missing(dir) {
			break
		}
	}
	if err != nil {
		os.RemoveAll(dir)
	}
	return dir, err
}

// Dir is the session's folder. Only the user can enter it.
func (s *Session) Dir() string { return s.tmp }

// Others lists the sources that are built for other programs only.
func (s *Session) Others() []string { return s.others }

// ErrStale means a source changed while it was compiled. Nothing was done.
var ErrStale = errors.New("a source changed during the compile")

// save does what Patch does for the units that the save hit, the pending ones
// and, if waiting is set, the waiting ones.
func (s *Session) save(files map[string]bool, hit map[*unit]bool, waiting bool, current func() bool) (res *Result, err error) {
	t0 := time.Now()
	units, gone := []*unit{}, []*unit{}
	for _, u := range s.units {
		if !hit[u] && !u.pending && !(u.waiting && waiting) {
			continue
		}
		if away, sure := s.vanished(u); !away {
			u.keep, u.skipped = s.object(u), false
			units = append(units, u)
		} else if !sure {
			return nil, ErrStale
		} else if s.part(u) {
			u.pending, gone = true, append(gone, u)
		} else {
			u.skipped = true
		}
	}
	s.asked = 0
	was := make([]compiled, len(units))
	for i, u := range units {
		was[i] = u.live()
	}
	defer func() {
		if !errors.Is(err, ErrWaiting) {
			s.release()
		}
	}()
	objs, errs := s.compileWhile(units, s.meanwhile)
	own, seen := slices.Clone(units), map[*unit]bool{}
	for more := s.beside(units, errs, seen); len(more) > 0 && s.ctx.Err() == nil; more = s.beside(units, errs, seen) {
		before := make([]compiled, len(more))
		for i, u := range more {
			before[i] = u.live()
		}
		o, e := s.compileWhile(more, s.meanwhile)
		for i, u := range more {
			if at := slices.Index(units, u); at >= 0 {
				objs[at], errs[at] = o[i], e[i]
				continue
			}
			units, was, objs, errs = append(units, u), append(was, before[i]), append(objs, o[i]), append(errs, e[i])
		}
	}
	if err := context.Cause(s.ctx); err != nil {
		return nil, err
	}
	stale := current != nil && !current()
	for i, u := range units {
		stale = stale || current != nil && errs[i] == nil && u.made == nil
	}
	if stale {
		return nil, ErrStale
	}
	s.unread.saved(s.known(files), s.units)
	// A mistake in a file that this save didn't touch was reported before.
	var mistakes, held []error
	old := 0
	failed := slices.Clone(errs)
	s.tie(units, errs)
	for i, u := range units {
		if errs[i] == nil || !hit[u] && len(hit) > 0 && !s.Strict {
			continue
		}
		if failed[i] == nil {
			held = append(held, errs[i])
		} else if mistakes = append(mistakes, errs[i]); len(hit) > 0 && !s.Strict && s.before(u, files) {
			old++
		}
	}
	if n := len(mistakes) + len(held); n > old && (s.Strict || len(hit) > 0 || n == len(units)) {
		s.untold = append(s.untold, s.refused(files)...)
		for _, u := range own {
			u.pending = u.pending || !u.waiting
		}
		if len(mistakes) > 0 {
			return nil, join(mistakes)
		}
		return nil, held[0]
	}
	var broken []error
	for i := len(units) - 1; i >= 0; i-- {
		if errs[i] != nil {
			if units[i].used && failed[i] != nil {
				broken = append(broken, errs[i])
			}
			units, objs, was = slices.Delete(units, i, i+1), slices.Delete(objs, i, i+1), slices.Delete(was, i, i+1)
		}
	}
	did := &Result{Compile: time.Since(t0), broken: join(broken), reasons: slices.Concat(s.unread.changes, s.untold, s.refused(files))}
	defer func() {
		if s.cut(err) {
			return
		}
		err = forbidden(err)
		s.untold = nil
		// A carried layout must reach every file that uses it, or none.
		keep := s.Rebuilds || did.carried || errors.Is(err, ErrWaiting) || errors.As(err, new(*Held))
		var re *link.Restart
		for _, u := range slices.Concat(units, gone) {
			u.pending = err != nil && keep
			u.waiting = errors.As(err, &re) && (re.Futile() || len(s.starting) > 0) && !keep
			if err == nil {
				u.was = compiled{}
			}
		}
		s.together(units, err)
	}()
	for i, u := range units {
		u.edited = u.edited || files[u.Source] || u.unites(files)
		if objs[i].fast {
			did.Fast++
		}
		if objs[i].again {
			did.Again++
		}
		did.Parts = append(did.Parts, objs[i].part...)
		if objs[i].whole != "" {
			did.Whole = append(did.Whole, demangle([]string{fmt.Sprintf("all of %s, as %s", filepath.Base(u.Source), objs[i].whole)})[0])
		}
		if u.edited && (objs[i].again || !objs[i].fast && objs[i].part == nil) {
			defer s.speedUp(u)
		}
	}
	did.Sources = len(units)
	if s.Debugged() {
		if _, err := s.plan(units, did); err != nil {
			return nil, err // before waiting for a program that is stopped
		}
	}
	if err := s.hold(); err != nil {
		return nil, err
	}
	if err := s.update(units, files, did); errors.As(err, new(*link.Restart)) && s.ctx.Err() != nil {
		return nil, context.Cause(s.ctx) // a compile that didn't end may be the reason
	} else if err != nil {
		return nil, err
	}
	if len(did.Jumps) > 0 {
		s.release()
		did.Forks, did.Behind = s.forked()
		s.nameForks()
	}
	did.Away, did.Later = s.away(units, was, files, len(did.Patched) == 0)
	for _, u := range units {
		if files[u.Source] && !u.lib && !s.part(u) && !slices.ContainsFunc(did.Rivals, func(r link.Rival) bool { return r.Source == u.Source }) {
			did.Unused = append(did.Unused, u.Source)
		}
	}
	return did, nil
}

// agree asks once for each stage of a save, however often it is linked.
func (s *Session) agree(stage int) error {
	if s.Agree == nil || s.asked >= stage {
		return nil
	}
	s.asked = stage
	return s.Agree(s.ctx, stage == 2)
}

// asCPP has what c++filt said before: a program may load a patched library
// many times a second, and each load waits for hcc.
var asCPP = struct {
	sync.Mutex
	names map[string]string
}{names: map[string]string{}}

// demangle makes C++ names readable. It leaves them alone if c++filt is
// missing.
func demangle(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	asCPP.Lock()
	defer asCPP.Unlock()
	if len(asCPP.names) > 10000 {
		clear(asCPP.names)
	}
	var unknown, in []string
	for _, n := range names {
		if _, ok := asCPP.names[n]; ok {
			continue
		}
		unknown = append(unknown, n)
		if runtime.GOOS == "darwin" {
			if strings.HasPrefix(n, "_Z") {
				n = "_" + n // c++filt expects the symbol, not the C++ name
			} else {
				n = inC(n)
			}
		}
		in = append(in, n)
	}
	if len(unknown) > 0 {
		cmd := exec.Command("c++filt")
		cmd.Stdin = strings.NewReader(strings.Join(in, "\n") + "\n")
		b, err := cmd.Output()
		said := strings.Split(strings.TrimSpace(string(b)), "\n")
		if err != nil || len(said) != len(unknown) {
			return names
		}
		for i, n := range unknown {
			asCPP.names[n] = said[i]
		}
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = asCPP.names[n]
	}
	return out
}

var (
	symbolWord = regexp.MustCompile(`(^|[ (*&])_[A-Za-z0-9_][\w$]*(\.\w+)*`)
	fileName   = regexp.MustCompile(`\.([chimoa]|ii|mm|cc|cp|cpp|cxx|c\+\+|cppm|ixx|hh|hpp|hxx|ipp|inl|dylib|so)$`)
)

// inC removes the underscore that macOS puts before the names of C in symbols.
func inC(text string) string {
	return symbolWord.ReplaceAllStringFunc(text, func(m string) string {
		name := strings.TrimLeft(m, " (*&")
		if strings.HasPrefix(name, "_Z") || strings.HasPrefix(name, "__Z") || fileName.MatchString(name) {
			return m
		}
		return m[:len(m)-len(name)] + name[1:]
	})
}
