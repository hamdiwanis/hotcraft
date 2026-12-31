package image

import (
	"bytes"
	"debug/elf"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Unwinder is a copy of the code that finds the callers of a function when it
// throws. Each copy has to be told about new code. The addresses are as linked.
type Unwinder struct {
	Register uint64 // 0 if it can't be found
	Search   uint64 // the first search may allocate memory
	Single   bool   // it takes one entry at a time, as LLVM's does
	Lent     bool   // other modules may throw with it
}

// UnwinderOf returns a module's own unwinder, or nil if it has none.
func UnwinderOf(path string) *Unwinder {
	if obj.Regular(path) != nil {
		return nil
	}
	e, err := elf.Open(path)
	if err != nil {
		return nil
	}
	defer e.Close()
	names := func(kind elf.SectionType) []byte {
		if s := e.SectionByType(kind); s != nil && int(s.Link) < len(e.Sections) {
			b, _ := e.Sections[s.Link].Data()
			return b
		}
		return nil
	}
	dynamic, all := names(elf.SHT_DYNSYM), names(elf.SHT_SYMTAB)
	has := func(names []byte, name string) bool { return bytes.Contains(names, []byte("\x00"+name+"\x00")) }

	at, exports, imports := map[string]uint64{}, map[string]bool{}, map[string]bool{}
	note := func(syms []elf.Symbol, dynamic bool) {
		for _, s := range syms {
			if s.Section == elf.SHN_UNDEF {
				imports[s.Name] = true
			} else {
				at[s.Name] = s.Value
				exports[s.Name] = exports[s.Name] || dynamic
			}
		}
	}
	const raise, resume, find = "_Unwind_RaiseException", "_Unwind_Resume", "_Unwind_Find_FDE"
	exceptions := e.Section(".gcc_except_table") != nil
	if exceptions || has(dynamic, raise) || has(dynamic, find) {
		syms, _ := e.DynamicSymbols()
		note(syms, true)
	}
	if imports[raise] || imports[resume] {
		return nil
	}
	if has(all, raise) || has(all, find) {
		syms, _ := e.Symbols()
		note(syms, false)
	}
	// Without symbols, it shows in what it asks the loader. Code with clean-up has
	// to use one, so it is its own if it isn't another library's.
	hidden := all == nil && exceptions && (imports["dl_iterate_phdr"] || imports["_dl_find_object"])
	for name := range imports {
		hidden = hidden && !strings.HasPrefix(name, "_Unwind_")
	}
	if at[raise] == 0 && at[find] == 0 && !hidden {
		return nil
	}
	u := &Unwinder{Register: at["__register_frame"], Search: at[find], Lent: exports[raise] || exports["__cxa_throw"]}
	if one := at["__unw_add_dynamic_fde"]; one != 0 {
		u.Register, u.Search, u.Single = one, 0, true
	}
	return u
}
