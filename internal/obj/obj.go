// Package obj reads object files into one model for Mach-O and ELF: atoms
// (a function or a variable each), the symbols that name them, and the
// relocations between them.
package obj

import (
	"bytes"
	"cmp"
	"debug/dwarf"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/decl"
)

type Kind uint8

const (
	Text   Kind = iota
	ROData      // constants, vtables, type info
	Data
	BSS
	TLS  // thread-local variables, or their descriptors on macOS
	Init // pointers to functions that run at startup
)

// Tentative is the Section of a variable of C without an initial value, with
// -fcommon: the linker makes one of all those with its name.
const Tentative = "COMMON"

// An Atom is a piece of an object file that is linked as a whole.
type Atom struct {
	Section  string
	Kind     Kind
	Align    uint64
	Lead     []byte // what a function has before it, and finds from its address
	Data     []byte // nil for BSS
	Size     uint64
	Relocs   []Reloc
	Names    []*Sym // named symbols at offset 0. That of a vtable on Windows is 8 bytes later
	EntSize  uint64 // of a section whose constants the linker merges
	Strings  bool   // each of those ends with a zero, and EntSize is that of a character
	CStrings bool   // it's one text, as in a Mac's object file
	Group    string // of all files' sections with this name, a linker takes one file's
	Index    int
	Addr     uint64 // in the debug information
	NoUnwind bool   // an exception can't pass this code: its unwind information has an unknown form
	Fitted   bool   // a function that is optimised, although its file isn't

	at func(off uint64) (*Atom, uint64) // what is off bytes after its start
}

// A Sym is a named place. Atom is nil if another object defines it. A
// reference to an unnamed place has an empty Name.
type Sym struct {
	Name   string
	Raw    string // the name in the file, if Name is a stable one made from it
	Atom   *Atom
	Off    uint64
	Size   uint64 // ELF
	Global bool
	Weak   bool
	Unique bool // gcc's STB_GNU_UNIQUE: weak, and one copy for all libraries, however they are loaded
	Picks  bool // an ifunc: a function that picks the one to use, at startup
	Hidden bool // from other modules
	Start  bool // the start of a section: a reference has the place in Add
	Shut   bool // others may use it, but its own module never uses theirs (protected)
}

type RelocKind uint8

const (
	Abs64         RelocKind = iota
	PCRel32                 // S + A - P
	PCRel64                 // S + A - P
	Call32                  // S + A - P, may go through a stub
	Call26                  // arm64 B/BL, may go through a stub
	Page21                  // arm64 ADRP
	PageOff12               // arm64 ADD or LDR/STR offset
	GOTPage21               // ADRP of a pointer to S
	GOTPageOff12            // LDR offset of a pointer to S
	GOTPCRel32              // PC-relative address of a pointer to S
	TPOffGOT32              // PC-relative address of S's offset from the thread pointer
	Diff32                  // S + A - Sub
	Diff64                  // S + A - Sub
	Offset32                // S + A - P in arm64 data, where no instruction shifts P
	TPPage21                // ADRP of S's offset from the thread pointer
	TPPageOff12             // LDR offset of S's offset from the thread pointer
	Abs32                   // S + A, below 4 GiB
	Abs32S                  // S + A, sign-extended
	TPOff32                 // S's offset from the thread pointer + A
	Unknown                 // can't be linked
	TLSPair32               // PC-relative address of S's module and its offset there
	TLSModule32             // PC-relative address of the file's module and 0
	TLSOff32                // S's offset in its module
	GOTOff64                // S + A - the program's global offset table
	GOTSlot64               // the same for a pointer to S
	TPHigh12                // arm64 ADD of bits 12 to 23 of S's offset from the thread pointer
	TPOff12                 // arm64 ADD or LDR/STR offset: its lower bits
	TLSDescPage21           // ADRP of S's descriptor
	TLSDescOff12            // its ADD or LDR offset
	TLSDescCall             // marks the call of the function in the descriptor
	TLSPairPage21           // ADRP of S's module and its offset there
	TLSPairOff12            // its ADD offset
	ImageRel32              // S + A - the start of the program's file in memory (Windows)
)

// Wide reports whether it's for 8 bytes.
func (k RelocKind) Wide() bool {
	return slices.Contains([]RelocKind{Abs64, PCRel64, Diff64, GOTOff64, GOTSlot64}, k)
}

type Reloc struct {
	Off  uint64
	Kind RelocKind
	Sym  *Sym
	Sub  *Sym
	Add  int64
	Tail uint8 // x86-64: bytes of the instruction after a PC-relative place

	Type        uint32 // of an Unknown one: the file's own number for it
	ThreadLocal bool   // S is one, and its address won't do
	Unread      bool   // it's in or behind an instruction that hotcraft doesn't know, so Tail may be wrong
}

// A Frame is the unwind information of one function: a DWARF FDE, and the
// CIE it refers to. The word at offset 4 of FDE is left for the linker. On Windows,
// FDE is an entry of .pdata, and CIE is nil.
type Frame struct {
	Func *Atom
	CIE  *Record
	FDE  *Record
}

type Record struct {
	Data   []byte
	Relocs []Reloc
}

type File struct {
	Path   string
	Atoms  []*Atom
	Defs   map[string]*Sym // named definitions
	Frames map[*Atom][]*Frame
	MachO  bool
	COFF   bool

	// Sections has the debug information. It fails with fs.ErrNotExist if the file at Path is gone or another one.
	Sections func() ([]DebugSection, error)

	ExecStack bool     // it puts code on the stack
	Makers    []string // the compiler (Linux)

	Root string    // set for a copy of the project's folders: strings for sanitizers have it
	Copy [2]string // the path of a copy that was compiled instead of a source, and the source's name

	// Vars and Funcs are what the debug information says about an optimised
	// file: where each variable is, by its name in the source, which functions
	// the source has, and which of them have no result.
	Vars  map[string]string
	Const map[string]bool // those that are const, and not in memory that can be written
	Funcs map[string]bool
	Void  map[string]bool

	// Lambdas has what the debug information says about lambdas, by the symbol
	// of the body. The caller fills it in.
	Lambdas map[string]Lambda
	Places  map[string]Place   // of the functions, likewise
	Inlined map[string][]Place // the functions that the compiler copied into each

	Nested map[string]Nested // by symbol

	Made []Made // in the order of the source. The caller fills it in

	Rows map[string]*Rows // of arrays that lead to compound literals, by their path in the source

	Temps map[string]string // of constants: which part of one leads to a temporary object, by its symbol

	Declared *decl.View // what the compiler read about functions, or nil

	arm64      bool
	places     places
	memory     map[string]*Sym // of variables, by their name in Vars
	symbols    map[string]*symbol
	original   *File            // what Call or Renumber made it from, or nil
	unnumbered *File            // the same with the names that Call gave, or nil
	called     map[Label]string // that Call gave
	pairs      map[string]Pair  // that Equate got
	numbers    map[string]int   // that Renumber gave
	compiled   map[string]int   // by the new ID: the compiler's number
	parts      map[*Atom][]*Sym
	excepts    map[*Atom][]int64         // where exception tables begin
	guarded    map[*Atom]map[int64]int64 // where texts begin and end that the address sanitizer knows
	optimised  bool
	bases      map[*Atom][]int64 // where tables in data begin
	fps        map[*Atom]string
	lines      *dwarf.Data // only line numbers
	same       func() bool // the file at Path is still this one
	pointers   map[uint64][]Local
	raw        []byte  // the whole file, or nil
	homes      []*File // see Graft

	Later func() []byte // the whole file, for who needs it after all
}

// rank puts the names that other files use first: gcc gives some functions a
// local one too (f.localalias).
func rank(n *Sym) int {
	if n.Global {
		return 0
	}
	return 1
}

// Weight is about how many bytes of memory it takes, without the debug
// information.
func (f *File) Weight() int {
	n := 0
	for _, a := range f.Atoms {
		n += int(unsafe.Sizeof(*a)) + len(a.Data) + len(a.Relocs)*int(unsafe.Sizeof(Reloc{})) + len(a.Names)*int(unsafe.Sizeof(Sym{}))
		for _, s := range a.Names {
			n += len(s.Name)
		}
	}
	return n
}

// Name returns the atom's name: that of its first symbol, or "".
func (a *Atom) Name() string {
	if len(a.Names) == 0 {
		return ""
	}
	return a.Names[0].Name
}

// Has reports whether one of the atom's names is this.
func (a *Atom) Has(name string) bool {
	return slices.ContainsFunc(a.Names, func(n *Sym) bool { return n.Name == name })
}

func Open(path string) (*File, error) { return open(path, false) }

// OpenOptimised is Open for a file that was compiled with optimisation.
func OpenOptimised(path string) (*File, error) { return open(path, true) }

// Damaged turns a panic into an error. The files that hcc reads are made by many
// tools, and can be cut off or overwritten.
func Damaged(path string, err *error) {
	if x := recover(); x != nil {
		*err = fmt.Errorf("%s is damaged, or hcc can't read it: %v", path, x)
	}
}

// Regular fails for what isn't a file: opening a pipe would wait for its other
// end.
func Regular(path string) error {
	fi, err := os.Stat(path)
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s isn't a regular file", path)
	}
	return err
}

func open(path string, optimised bool) (_ *File, err error) {
	defer Damaged(path, &err)
	was, err := os.Stat(path)
	if err == nil {
		err = Regular(path)
	}
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := &File{Path: path, optimised: optimised, Defs: map[string]*Sym{}, Frames: map[*Atom][]*Frame{}}
	switch {
	case bytes.HasPrefix(b, []byte("\x7fELF")):
		err = f.readELF(b)
	case bytes.HasPrefix(b, []byte("\xcf\xfa\xed\xfe")):
		f.arm64 = true
		err = f.readMachO(b)
	case coff.Is(b):
		err = f.readCOFF(b)
	default:
		err = fmt.Errorf("not an ELF or Mach-O object (is -flto on?)")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, a := range f.Atoms {
		a.Index = i
		slices.SortStableFunc(a.Names, func(a, b *Sym) int { return cmp.Compare(rank(a), rank(b)) })
	}
	if optimised {
		if err := f.readVars(b); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	} else {
		f.nameStatics(b)
		if err := errors.Join(f.nameLiterals(b), f.fit(b), f.nest(b)); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	f.places = places{}
	read := f.Sections
	f.same = func() bool {
		now, err := os.Stat(f.Path)
		return err == nil && os.SameFile(was, now) && was.ModTime().Equal(now.ModTime())
	}
	f.Sections = func() ([]DebugSection, error) {
		if !f.same() {
			return nil, fs.ErrNotExist
		}
		return read()
	}
	f.readLines(b)
	f.dropOldNames()
	return f, nil
}

// AddressSanitizer's strings have such a name in clang. Without it they have none.
var literal = regexp.MustCompile(`^_?\.str(\.\d+)?$`)

// inFunction matches clang's names of statics, but not gcc's of constants, as in C.25.0.
var inFunction = regexp.MustCompile(`^([^.]+)\.[^.\d]`)

var numbered = regexp.MustCompile(`^(.+)\.\d+$`)

// nameStatics gives the statics inside C functions names that don't depend
// on the rest of the file. gcc calls them n.0, n.1 and so on, in an order
// that any edit can change; here they become n@function.
func (f *File) nameStatics(b []byte) {
	if !slices.ContainsFunc(f.Atoms, func(a *Atom) bool {
		return a.Kind != Text && slices.ContainsFunc(a.Names, func(n *Sym) bool { return !n.Global && numbered.MatchString(n.Name) })
	}) {
		return
	}
	owners := f.owners(b)
	users := map[*Atom][]*Atom{}
	for _, a := range f.Atoms {
		if a.Kind != Text {
			continue
		}
		for _, r := range a.Relocs {
			if t := r.Sym.Atom; t != nil && t.Kind != Text && !slices.Contains(users[t], a) {
				users[t] = append(users[t], a)
			}
		}
	}
	seen := map[string]int{}
	for _, a := range f.Atoms {
		if a.Kind == Text {
			continue
		}
		for _, n := range a.Names {
			m := numbered.FindStringSubmatch(n.Name)
			if n.Global || m == nil || compound.MatchString(n.Name) {
				continue
			}
			in := owners[a]
			if fn := inFunction.FindStringSubmatch(m[1]); in == "" && fn != nil {
				in = fn[1]
			}
			if in == "" && len(users[a]) == 1 {
				in = users[a][0].Name()
			}
			name := m[1] + "@" + in
			if seen[name]++; seen[name] > 1 { // two of the same name, in different blocks
				name += fmt.Sprint("#", seen[name])
			}
			f.rename(n, name)
		}
	}
}

func (f *File) rename(n *Sym, name string) {
	delete(f.Defs, n.Name)
	n.Raw, n.Name = n.Name, name
	f.Defs[name] = n
}

// IsPart reports whether a function is a piece of another one that the
// compiler moved away because it rarely runs. Only that function enters it,
// at any place.
func IsPart(name string) bool { return part.MatchString(name) || tryPart.MatchString(name) }

var part = regexp.MustCompile(`\.cold(\.\d+)?$`)

// Coroutine returns the coroutine that a function goes on with after it was
// suspended, or "". With clang, an optimised object doesn't say what such a
// coroutine keeps (hidden).
func Coroutine(name string) (of string, hidden bool) {
	m := resumes.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], m[2] != "actor"
}

// clang's noalloc begins a coroutine in the frame of another one.
var resumes = regexp.MustCompile(`^(.+)\.(resume|destroy|cleanup|noalloc|actor)(?:\.(?:part|isra|constprop|localalias)(?:\.\d+)?)*$`)

// Begins returns the function that begins a coroutine which Coroutine returned. gcc
// has that name in the one of the frame: _Z1fPZ1fvE8_Z1fv.Frame is for _Z1fv.
func Begins(of string) string {
	s, _ := strings.CutSuffix(of, ".Frame")
	for i := 1; i < len(s); i++ {
		if n := len(s) - i + len(".Frame"); strings.HasPrefix(s[i:], "_Z") && strings.HasSuffix(s[:i], strconv.Itoa(n)) {
			return s[i:]
		}
	}
	return s
}

// Coroutine reports whether a function begins a coroutine, or goes on with one.
func (a *Atom) Coroutine() bool {
	resumes := func(a *Atom) bool {
		of, _ := Coroutine(a.Name())
		return of != "" && a.Kind == Text
	}
	return resumes(a) || slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Sym.Atom != nil && resumes(r.Sym.Atom) })
}

// IsVTable and IsTypeInfo recognize the Itanium C++ ABI's special data, with
// or without macOS's leading underscore.
func IsVTable(name string) bool {
	n := "_" + strings.TrimLeft(name, "_")
	return strings.HasPrefix(name, "??_7") || strings.HasPrefix(name, "??_8") || strings.HasPrefix(n, "_ZTV") || strings.HasPrefix(n, "_ZTT") || strings.HasPrefix(n, "_ZTC")
}

func IsTypeInfo(name string) bool {
	n := "_" + strings.TrimLeft(name, "_")
	return strings.HasPrefix(name, "??_R") || throws.MatchString(name) || strings.HasPrefix(n, "_ZTI") || strings.HasPrefix(n, "_ZTS")
}

// throws matches what says on Windows which type a throw has: _TI1H, _CTA1H, and _CT??_R0H@84.
var throws = regexp.MustCompile(`^_(TI|CTA)[C-X]*\d|^_CT\?\?_R`)

// Sanitizers and coverage tell their libraries about a file's variables with these.
func instruments(name string) bool { return instrumentation.MatchString(name) }

var instrumentation = regexp.MustCompile(`^_sub_[ID]_\d+_\d+$|^_*[a-z]+san\.module_[cd]tor$`)

// IsStartup reports whether a function only runs at startup, to construct
// globals, or at exit, to destroy an array. The compiler numbers them.
func IsStartup(name string) bool {
	n := strings.TrimLeft(name, "_")
	return strings.HasPrefix(name, "??__E") || strings.HasPrefix(name, "??__F") || instruments(name) || strings.HasPrefix(n, "GLOBAL__") || strings.HasPrefix(n, "ZGIW") || strings.HasPrefix(n, "cxx_global_var_init") ||
		strings.HasPrefix(n, "cxx_global_array_dtor") || strings.Contains(n, "__static_initialization_and_destruction_") ||
		arrayDtor.MatchString(name)
}

var arrayDtor = regexp.MustCompile(`^__tcf_\d+$`)
