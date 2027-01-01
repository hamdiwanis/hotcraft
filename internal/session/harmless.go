package session

import (
	"regexp"
	"runtime"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/code"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

var (
	allocator = regexp.MustCompile(`malloc|calloc|realloc|memalign|aligned_alloc|free|^_Zd[al]P|^(tiny|small|medium|large|nanov?2?|szone)_`)
	unlocks   = regexp.MustCompile(`(?i)unlock|^sem_post$|^LeaveCriticalSection$`)

	destructor = regexp.MustCompile(`^_ZN.*D[0-2](B\w+)?Ev$`)

	// What these own is on the heap, and stays there.
	owners = regexp.MustCompile(`^_ZN(Ss|Sa|K?St(3__1)?(7__cxx11)?\d+(basic_string|basic_[io]?stringstream|vector|_Vector_base|deque|_Deque_base|list|_List_base|forward_list|_Fwd_list_base|map|set|multimap|multiset|_Rb_tree|__tree|unordered_\w+|_Hashtable|__hash_table|shared_ptr|__shared_ptr|__shared_count|weak_ptr|function|_Function_base|any|allocator|new_allocator|__new_allocator|\w*_error|\w*exception|out_of_range|invalid_argument|bad_\w+)[ID])|^_ZNSt(3__1)?10unique_ptrI.*14default_delete`)

	// These keep the loader's lock while they call the program.
	loader = regexp.MustCompile(`^(dl_iterate_phdr|dlm?open|dlclose|dlv?sym)$`)

	library = regexp.MustCompile(`^_ZN?K?(S[abdiost]|9__gnu_cxx)`)
)

// trivial reports whether nothing is lost but memory if a destructor doesn't
// run.
func trivial(f *obj.File, dtor *obj.Sym, depth int) bool {
	n := bare(dtor.Name)
	if owners.MatchString(n) || strings.HasPrefix(n, "_ZN9__gnu_cxx13new_allocator") {
		return true
	}
	a := dtor.Atom
	if a == nil {
		if d := f.Defs[dtor.Name]; d != nil {
			a = d.Atom
		}
	}
	if a == nil || depth > 16 {
		return false
	}
	c, err := code.Read(runtime.GOARCH, a.Data, nil)
	if err != nil || c.Writes {
		return false
	}
	for _, r := range a.Relocs {
		n := bare(r.Sym.Name)
		if r.Sym.Atom != nil && r.Sym.Atom.Kind != obj.Text && !strings.HasPrefix(n, "_ZTV") {
			return false
		}
		if (r.Sym.Atom == nil || r.Sym.Atom.Kind == obj.Text) && !(destructor.MatchString(n) && trivial(f, r.Sym, depth+1)) && !noise[n] {
			return false
		}
	}
	return true
}

var noise = map[string]bool{"__stack_chk_fail": true, "__stack_chk_guard": true, "__gxx_personality_v0": true, "_Unwind_Resume": true}

// harmless reports whether a library's function takes no lock and leaves
// nothing half done, or ends the program on purpose.
func harmless(name string) bool {
	name = strings.TrimPrefix(name, "_platform_")
	return pure.MatchString(name)
}

var pure = regexp.MustCompile(`^(__|__isoc23_)?(` +
	`(str|wcs)n?(len|cpy|cat|cmp|dup|chr|rchr|str|spn|cspn|pbrk|tok|tok_r|coll|xfrm|sep)|str(n?casecmp|casestr|lcpy|lcat|chrnul)|stpn?cpy|wcpn?cpy|` +
	`w?mem(cpy|move|set|cmp|chr|rchr|mem|pcpy|ccpy)|rawmemchr|bcopy|bzero|bcmp|index|rindex|` +
	`ato(i|l|ll|f)|(str|wcs)to(l|ll|ul|ull|d|f|ld|imax|umax)|abs|labs|div|ldiv|bsearch|qsort(_r)?|` +
	`abort|raise|assert_fail|assert_perror_fail|assert_rtn|assert|cxa_(re)?throw|cxa_bad_cast|cxa_bad_typeid|cxa_pure_virtual|cxa_call_terminate|cxa_throw_bad_array_new_length)(_chk)?$` +
	`|^_ZSt(9terminate|\d+__throw_|21__glibcxx_assert_fail)|^_ZNSt3__1\d+(__throw_|__libcpp_verbose_abort)|^_Unwind_Resume$` +
	`|^__aarch64_(cas|swp|ld)|^_ZNK?(Ss|St7__cxx1112basic_string|St3__112basic_string)`)

// onlyReads reports whether a function leaves alone what its pointers and
// references point to. A C++ name says it: all of them are to const. this says
// whether the pointer in question may be the object of a method.
func onlyReads(name string, this bool) bool {
	if !strings.HasPrefix(name, "_Z") {
		return false
	}
	text, _, _ := strings.Cut(demangle([]string{name})[0], " [")
	sig, method := strings.CutSuffix(text, " const")
	if this && !method && !free.MatchString(name) || !strings.HasSuffix(sig, ")") {
		return false
	}
	depth, end := 0, len(sig)-1
	for i := end; i >= 0; i-- {
		switch c := sig[i]; {
		case c == ')' || c == '>' || c == ']' || c == '}':
			depth++
		case c == '(' || c == '<' || c == '[' || c == '{':
			depth--
		}
		if depth == 1 && sig[i] == ',' || depth == 0 {
			p := strings.TrimSpace(sig[i+1 : end])
			if p == "..." || strings.HasSuffix(p, "&&") || strings.HasSuffix(p, "]") {
				return false
			}
			if q := strings.TrimRight(p, "*&"); q != p && (len(p)-len(q) > 1 || !strings.HasSuffix(q, " const")) {
				return false
			}
			end = i
		}
		if depth == 0 {
			return true
		}
	}
	return false
}

// free matches functions that can't be methods.
var free = regexp.MustCompile(`^_Z(St)?\d`)
