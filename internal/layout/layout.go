// Package layout reads the memory layout of a file's types from its debug
// information. Objects of a type whose layout changed already exist in the
// program with the old one, so such a change can't be patched in.
package layout

import (
	"cmp"
	"debug/dwarf"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/shared"
)

// Types maps each named struct, class and union to a description of its
// layout, "variable NAME" to the type of each static or global variable, and
// "function SYMBOL" to the types of its result and parameters.
//
// "object SYMBOL" is the name of a variable's own type, if that is one of
// these or an array of them, and "carries TYPE" is there for each type in a
// HOTCRAFT_CARRIES.
//
// "kind of TYPE" says how objects of a class are copied and destroyed, and
// "enum NAME" has the values of an enum that a variable or a member has.
//
// "blocks of VARIABLE" says where a function declares its static variables of
// this name, if there are several. "blocks of class NAME" is there for a class
// with methods in a function, also if it is the only one.
//
// "alias NAME" is the class that a typedef or using stands for, or a pointer to
// one or an array, and how objects of that are laid out.
//
// Several can have the same name, in other blocks or in overloads of a function.
// Then each is on a line of its own, in the order of the source, and what tells
// the function follows after a tab.
type Types map[string]string

// Compiler is the name under which Types has the compiler's version.
const Compiler = "the compiler"

// Cxx is in Types if gcc took the file for C++.
const Cxx = "C++"

func version(producer string) string {
	producer, _, _ = strings.Cut(producer, " -")
	if f := strings.SplitN(producer, " ", 3); f[0] == "GNU" && len(f) == 3 {
		return f[2] // without the language
	}
	return producer
}

// Lambdas has what the debug information says about each lambda, by the symbol
// of its body, or by those of the functions made for it if that has none.
type Lambdas map[string]obj.Lambda

// Read reads an object file. source returns the text of a file that it was
// compiled from.
func Read(path string, source func(string) ([]byte, error)) (Types, Lambdas, error) {
	types, lambdas, _, err := ReadAll(path, source)
	return types, lambdas, err
}

// ReadAll is Read with the names that macros make.
func ReadAll(path string, source func(string) ([]byte, error)) (Types, Lambdas, []obj.Made, error) {
	file, syms, err := open(path)
	if err != nil {
		return nil, nil, nil, err
	}
	if file == nil {
		return Types{}, nil, nil, nil // the source is empty
	}
	out, lambdas, names, err := readAll(file, syms, source)
	return shared.Keys(out), lambdas, names, err
}

// ReadUnit is Read for one unit of a program, without the lambdas. names has
// the program's symbols by address.
func ReadUnit(d *dwarf.Data, names map[uint64]string, addresses []byte, threadLocals []string) (Types, error) {
	out, _, _, err := readAll(d, symbols{names: names, table: addresses, threadLocals: threadLocals}, nil)
	return shared.Keys(out), err
}

func readAll(file *dwarf.Data, syms symbols, source func(string) ([]byte, error)) (out Types, lambdas Lambdas, names []obj.Made, err error) {
	d := &data{Data: file, named: map[dwarf.Offset]string{}, enums: map[dwarf.Offset]string{}, stored: Types{}, has: map[string]bool{}, places: map[dwarf.Offset]string{}}
	out, lambdas = Types{}, Lambdas{}
	calls := &operators{declared: map[dwarf.Offset]declaration{}, class: map[dwarf.Offset]*dwarf.Entry{}, body: map[dwarf.Offset][]string{}, passed: map[dwarf.Offset]bool{}, source: source, read: map[string]*text{}, inlined: map[string]int{}, statics: map[variable][]spot{}, functions: map[string]string{}, begins: map[string]spot{},
		objects: objects{symbols: syms}}
	if err := walk(d, d.Reader(), "", out, calls); err != nil {
		return nil, nil, nil, err
	}
	for _, f := range calls.later {
		if err := f(); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := calls.strays(d, out); err != nil {
		return nil, nil, nil, err
	}
	calls.blocks(out)
	if err := calls.made(d); err != nil {
		return nil, nil, nil, err
	}
	for decl, symbols := range calls.body {
		e := calls.class[decl]
		if e == nil {
			continue
		}
		l := obj.Lambda{}
		if l.Captures, err = describe(d, e); err != nil {
			return nil, nil, nil, err
		}
		if i, ok := e.Val(dwarf.AttrDeclFile).(int64); ok && int(i) < len(calls.files) && calls.files[i] != nil {
			l.File = calls.files[i].Name
		}
		l.Line, _ = e.Val(dwarf.AttrDeclLine).(int64)
		l.Column, _ = e.Val(dwarf.AttrDeclColumn).(int64)
		if l.Text = calls.text(l); l.Text != "" {
			l.Before = calls.file(l.File).Before(int(l.Line), int(l.Column))
			l.Head, l.Body = calls.file(l.File).Lambda(int(l.Line), int(l.Column))
		}
		for _, s := range symbols {
			lambdas[s] = l
		}
	}
	err = calls.objects.add(d, out)
	maps.Copy(out, d.stored)
	return out, lambdas, calls.inOrder(), err
}

// data knows the full names of the types that have an entry, and of those
// that another file has.
type data struct {
	*dwarf.Data
	named  map[dwarf.Offset]string
	enums  map[dwarf.Offset]string
	places map[dwarf.Offset]string // the functions that enums are in
	stored Types
	has    map[string]bool // by the name and the place of the enum
	owner  string          // what is being described
	found  *[]string       // gets the values of enums instead of stored
}

// operators collects the operator() of unnamed classes, which is what a
// lambda is: the class it is declared in, and the symbol of its body.
type operators struct {
	class map[dwarf.Offset]*dwarf.Entry
	body  map[dwarf.Offset][]string
	files []*dwarf.LineFile
	dir   string

	source func(string) ([]byte, error) // or nil
	read   map[string]*text

	statics  map[variable][]spot
	numbered []numbered

	inlined map[string]int // by function: lambdas whose bodies have no symbol

	member    bool              // a class is being read
	in        string            // the symbol of the function that is being read
	functions map[string]string // by symbol: the scope of what is in them
	begins    map[string]spot   // by symbol

	passed map[dwarf.Offset]bool // structs without a name that have an entry
	bare   []*dwarf.Entry        // others, outside of classes

	objects objects
	later   []func() error // descriptions, which need the names of all types

	// Variables of classes and namespaces may be declared in one place and
	// defined in another.
	declared map[dwarf.Offset]declaration
}

type declaration struct {
	scope string
	entry *dwarf.Entry
}

func (o *operators) variable(d *data, e *dwarf.Entry, scope, name, in string, out Types) error {
	typed := e
	of, _ := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
	if decl, ok := o.declared[of]; ok {
		scope = decl.scope
		name, _ = decl.entry.Val(dwarf.AttrName).(string)
		if e.Val(dwarf.AttrType) == nil {
			typed = decl.entry
		}
	}
	loc, _ := e.Val(dwarf.AttrLocation).([]byte)
	// On arm64, compilers don't say where a thread-local is.
	if in == nowhere {
		scope, in = o.function(o.objects.find(loc))
	}
	if own, _ := e.Val(dwarf.AttrName).(string); own != "" {
		home := in
		symbol := strings.TrimLeft(o.objects.find(loc), "_")
		if fn, _, ok := strings.Cut(symbol, fmt.Sprint("E", len(own), own)); ok && in == "" && strings.HasPrefix(fn, "ZZ") {
			home = "_" + fn[1:] // clang has left the function out
		}
		o.note(e, own, home, false)
	}
	if (static(loc) || e.Val(dwarf.AttrLocation) == nil && o.objects.threadLocal(name)) && o.objects.see(e, scope+name, loc) {
		d.owner = scope + name
		o.spot(e, scope, name, in, loc)
		t, err := typeName(d, typed, false, 0)
		at, _ := o.objects.address(loc)
		// On Linux, the linker compares the sizes of the others.
		if err == nil {
			t, err = table(d, typed, t, runtime.GOOS == "linux" || o.objects.constant[at])
		}
		if symbol := o.objects.find(loc); err == nil && symbol != "" && strings.Contains(t, array) {
			out["array "+symbol] = t
		}
		out.add("variable "+scope+name, t, in)
		return err
	}
	return nil
}

// strays adds structs without a name that nothing refers to. gcc leaves out their
// typedef if the code only casts to it.
func (o *operators) strays(d *data, out Types) error {
	bare := slices.DeleteFunc(o.bare, func(e *dwarf.Entry) bool { return o.passed[e.Offset] })
	if len(bare) == 0 {
		return nil
	}
	used := map[dwarf.Offset]bool{}
	for r := d.Reader(); ; {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil {
			break
		}
		if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok {
			used[at] = true
		}
	}
	for _, e := range bare {
		if used[e.Offset] {
			continue
		}
		l, err := describe(d, e)
		if err != nil {
			return err
		}
		out.add("an (unnamed struct)", l, "")
	}
	return nil
}

// clang gives a function that it inlines everywhere a second entry, without a
// name, for its static variables.
const nowhere = "?"

// function returns the scope and the symbol of the function that a static
// variable is in, from its own symbol.
func (o *operators) function(symbol string) (scope, in string) {
	if fn, _, ok := strings.Cut(symbol, "."); ok && !strings.Contains(symbol, "_ZZ") {
		if s := o.functions[fn]; s != "" {
			return s, fn
		}
		fn = strings.TrimPrefix(fn, "_") // Mach-O
		return fn + "::", fn
	}
	if rest, ok := strings.CutPrefix("_"+strings.TrimLeft(symbol, "_"), "_ZZ"); ok {
		for i := len(rest); i > 0; i = strings.LastIndex(rest[:i], "E") {
			if s := o.functions["_Z"+rest[:i]]; s != "" {
				return s, "_Z" + rest[:i]
			}
		}
	}
	return "::", ""
}

func (o *operators) describe(d *data, e *dwarf.Entry, out Types, name string) {
	in := o.in
	o.later = append(o.later, func() error {
		d.owner = name
		l, err := describe(d, e)
		out.add(name, l, in)
		return err
	})
}

// text returns a lambda's source up to the end of its body, without the layout
// of its lines. clang doesn't give the column; there it is all that the line
// begins.
func (o *operators) text(l obj.Lambda) string {
	if l.Line < 1 {
		return ""
	}
	lines := o.file(l.File).lines
	if l.Line > int64(len(lines)) || l.Column > int64(len(lines[l.Line-1])) {
		return ""
	}
	var words []string
	open, body := 0, false
	for i, s := range lines[l.Line-1:] {
		if i == 0 {
			s = s[max(l.Column, 1)-1:]
		}
		for at, c := range s {
			switch {
			case c == '{':
				open++
				body = true
			case c == '}' && open > 0:
				open--
				if open == 0 && l.Column > 0 {
					return strings.Join(append(words, strings.Fields(s[:at])...), " ")
				}
			}
		}
		if words = append(words, strings.Fields(s)...); body && open == 0 {
			return strings.Join(words, " ")
		}
	}
	return ""
}

type text struct {
	*decl.Source
	lines []string
}

// file returns a source file, or an empty one if it can't be read.
func (o *operators) file(name string) *text {
	if !filepath.IsAbs(name) {
		name = filepath.Join(o.dir, name)
	}
	t := o.read[name]
	if t == nil {
		var b []byte
		if o.source != nil {
			b, _ = o.source(name)
		}
		t = &text{decl.Scan(string(b)), strings.Split(string(b), "\n")}
		o.read[name] = t
	}
	return t
}

func isCall(name string) bool { return name == "operator()" || strings.HasPrefix(name, "operator()<") }

// symbol returns the symbol of a function with code, or "". gcc only gives the
// address.
func (o *operators) symbol(e *dwarf.Entry) string {
	if s, _ := e.Val(dwarf.AttrLinkageName).(string); s != "" {
		return mangle.Plain(s)
	}
	at, ok := e.Val(dwarf.AttrLowpc).(uint64)
	if !ok {
		return ""
	}
	return o.objects.names[at]
}

// Compilers write a place or a number into the names of templates that are
// used with an unnamed type: Box<(lambda at a.cpp:5:13)>, Box<<lambda(auto:7)> >.
var position = regexp.MustCompile(`([(](?:lambda|unnamed[^()]*|anonymous (?:struct|class|union|enum))) at [^()]*:\d+:\d+[)]|(\bauto):\d+`)

// plain returns a type's name without them.
func plain(name string) string {
	if !strings.Contains(name, " at ") && !strings.Contains(name, "auto:") {
		return name
	}
	return position.ReplaceAllStringFunc(name, func(s string) string {
		if at := strings.Index(s, " at "); at >= 0 {
			return s[:at] + ")"
		}
		return "auto"
	})
}

var nameless = regexp.MustCompile(`[(<](lambda|unnamed|anonymous (struct|class|union|enum))`)

// Nameless reports whether a type is in a lambda, or made with a type that has
// no name. Others can have the same name.
func Nameless(name string) bool { return nameless.MatchString(name) || mangled.MatchString(name) }

// add adds what is in a function, or in "". Templates used with several unnamed
// types can have the same name; their order says nothing. Lambdas' captures are
// compared apart, so there it's enough to know which layouts there are.
func (t Types) add(name, layout, in string) {
	apart := nameless.MatchString(name)
	if in != "" && !apart {
		layout += "\t" + in
	}
	if was, ok := t[name]; ok {
		all := append(strings.Split(was, "\n"), layout)
		if apart {
			slices.Sort(all)
		}
		if strings.Contains(name, "lambda") {
			all = slices.Compact(all)
		}
		layout = strings.Join(all, "\n")
	}
	t[name] = layout
}

var mangled = regexp.MustCompile(`\b_+Z[\w$.]+|\?[\w$.?@<>*]+`)

// Rename returns the types with the symbols in their names replaced.
func (t Types) Rename(to func(symbol string) string) Types {
	rename := func(s string) string {
		if !strings.Contains(s, "_Z") && !strings.Contains(s, "?") {
			return s
		}
		return mangled.ReplaceAllStringFunc(s, to)
	}
	out := make(Types, len(t))
	for n, l := range t {
		out[rename(n)] = rename(l)
	}
	return out
}

// same reports whether nothing changed but the use of a template with more or
// fewer unnamed types.
func same(old, new string) bool {
	few, many := strings.Split(old, "\n"), strings.Split(new, "\n")
	if len(few) > len(many) {
		few, many = many, few
	}
	for _, l := range few {
		i := slices.Index(many, l)
		if i < 0 {
			return false
		}
		many = slices.Delete(many, i, i+1)
	}
	return true
}

// holder is what libc++ keeps the lambda of a std::function in. Another lambda
// has another one, though the name is the same.
var holder = regexp.MustCompile(`^std::__\w+::__function::__\w+<\(lambda\)`)

// frame matches the name of a coroutine's frame. Only its own functions use one,
// and a coroutine stays with those that it began with.
var frame = regexp.MustCompile(`\.(Frame|coro_frame_ty)\b`)

// Changed lists the types whose layout differs, among those both files have.
func Changed(old, new Types) []string {
	var out []string
	for n, l := range new {
		if o, ok := old[n]; ok && n != Compiler && !strings.HasPrefix(n, "object ") && !strings.HasPrefix(n, "array ") && !holder.MatchString(n) && !frame.MatchString(n) && compare(n, o, l) != alike {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Unclear reports whether one of several with the same name was added or
// removed, so nobody can tell which of the others is which.
func Unclear(name, old, new string) bool {
	return name != Compiler && compare(name, old, new) == unclear
}

type difference int

const (
	alike difference = iota
	unclear
	differs
)

func compare(name, old, new string) difference {
	if old == new {
		return alike
	}
	if strings.HasPrefix(name, "blocks of ") {
		return mixed(old, new, strings.HasPrefix(name, "blocks of "+class))
	}
	if nameless.MatchString(name) {
		if same(old, new) {
			return alike
		}
		return differs
	}
	like := func(a, b string) bool { return a == b }
	if strings.HasPrefix(name, "enum ") {
		like = func(a, b string) bool { return Renumbered(a, b, true) == "" }
	}
	if strings.HasPrefix(name, "alias ") { // the class itself has an entry of its own
		like = func(a, b string) bool {
			was, old, _ := strings.Cut(a, means)
			is, new, _ := strings.Cut(b, means)
			return was == is || old == new
		}
	}
	pairs := func(a, b []string) difference {
		if len(a) == len(b) {
			if slices.EqualFunc(a, b, like) {
				return alike
			}
			return differs
		}
		all := append(slices.Clone(a), b...)
		if !slices.ContainsFunc(all, func(l string) bool { return l != all[0] }) {
			return alike
		}
		return unclear
	}
	was, order := byFunction(old)
	is, others := byFunction(new)
	var gone, came []string
	out := alike
	for _, in := range order {
		if is[in] == nil {
			gone = append(gone, was[in]...)
		} else {
			out = max(out, pairs(was[in], is[in]))
		}
	}
	for _, in := range others {
		if was[in] == nil {
			came = append(came, is[in]...)
		}
	}
	if len(gone) > 0 && len(came) > 0 { // maybe a function with other parameters
		out = max(out, pairs(gone, came))
	}
	return out
}

func byFunction(all string) (map[string][]string, []string) {
	out, order := map[string][]string{}, []string{}
	for l := range strings.SplitSeq(all, "\n") {
		l, in, _ := strings.Cut(l, "\t")
		if out[in] == nil {
			order = append(order, in)
		}
		out[in] = append(out[in], l)
	}
	return out, order
}

// After returns the types that a program may have objects of after a patch: also
// those that are gone from its source, because their objects aren't.
func After(old, new Types) Types {
	out := maps.Clone(new)
	for n, l := range old {
		now, ok := new[n]
		switch {
		case !ok && !strings.HasPrefix(n, "object ") && !strings.HasPrefix(n, "carries ") && !strings.HasPrefix(n, "array "):
			out[n] = l
		case ok && nameless.MatchString(n) && !strings.Contains(n, "lambda"): // several structs without a name
			for _, l := range strings.Split(l, "\n") {
				if !slices.Contains(strings.Split(now, "\n"), l) {
					out.add(n, l, "")
				}
			}
		case ok && now != l && !strings.HasPrefix(n, "object ") && !strings.HasPrefix(n, "array "): // also those in functions that are gone
			is, _ := byFunction(now)
			for _, l := range strings.Split(l, "\n") {
				if l, in, _ := strings.Cut(l, "\t"); is[in] == nil {
					out.add(n, l, in)
				}
			}
		}
	}
	return out
}

// copied returns the symbol of a body that only its callers have, if it has a
// static variable: that is in the symbol of the variable.
func (o *operators) copied(d *data, e *dwarf.Entry) (string, error) {
	r := d.Reader()
	r.Seek(e.Offset)
	for depth := 0; ; {
		e, err := r.Next()
		if err != nil || e == nil {
			return "", err
		}
		if name, _ := e.Val(dwarf.AttrName).(string); e.Tag == dwarf.TagVariable && name != "" {
			loc, _ := e.Val(dwarf.AttrLocation).([]byte)
			fn, ok := strings.CutPrefix(strings.TrimLeft(o.objects.find(loc), "_"), "ZZ")
			if i := strings.LastIndex(fn, fmt.Sprint("E", len(name), name)); ok && i > 0 {
				return "_Z" + fn[:i], nil
			}
		}
		switch {
		case e.Tag == 0:
			depth--
		case e.Children && (depth == 0 || e.Tag == dwarf.TagLexDwarfBlock):
			depth++
		case e.Children:
			r.SkipChildren()
		}
		if depth <= 0 {
			return "", nil
		}
	}
}

func walk(d *data, r *dwarf.Reader, scope string, out Types, calls *operators) error {
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil || e.Tag == 0 {
			return nil
		}
		name, _ := e.Val(dwarf.AttrName).(string)
		inner, in, member := scope, calls.in, calls.member
		switch e.Tag {
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			decl, _ := e.Val(dwarf.AttrDeclaration).(bool)
			if name != "" {
				d.named[e.Offset] = scope + plain(name)
			}
			if name != "" && !decl {
				calls.describe(d, e, out, scope+plain(name))
				if err := calls.local(d, e, scope, name); err != nil {
					return err
				}
				out.add("kind of "+scope+plain(name), d.kind(e), calls.in)
			}
			if name == "" && !decl && e.Tag == dwarf.TagClassType { // clang leaves out the call of a lambda that it only copied
				calls.class[e.Offset] = e
			}
			if name == "" && !decl && e.Children {
				m, lambda := d.Reader(), false
				m.Seek(e.Offset)
				m.Next()
				for {
					c, err := m.Next()
					if err != nil {
						return err
					}
					if c == nil || c.Tag == 0 {
						break
					}
					if n, _ := c.Val(dwarf.AttrName).(string); c.Tag == dwarf.TagSubprogram && isCall(n) {
						delete(calls.class, e.Offset)
						calls.class[c.Offset], lambda = e, true
						if s := calls.symbol(c); s != "" {
							calls.body[c.Offset] = append(calls.body[c.Offset], s)
						} else if c.Val(dwarf.AttrInline) != nil {
							fn := strings.TrimSuffix(scope, "::")
							calls.inlined[fn]++
							calls.describe(d, e, out, fmt.Sprintf("lambda in %s, number %d", fn, calls.inlined[fn]))
						}
					}
					if c.Children {
						m.SkipChildren()
					}
				}
				if !lambda && !calls.member {
					calls.bare = append(calls.bare, e)
				}
			}
			inner += plain(name) + "::"
			calls.member = true
		case dwarf.TagTypedef:
			if off, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok && d.enums[off] == "" {
				d.enums[off], d.places[off] = scope+name, calls.in
			}
			t, err := unnamed(d, e)
			if err != nil {
				return err
			}
			if t != nil {
				d.named[e.Offset] = scope + plain(name)
				calls.passed[t.Offset] = true
				calls.describe(d, t, out, scope+plain(name))
			} else if n := scope + plain(name); !strings.HasPrefix(n, "std::") && !nameless.MatchString(n) {
				in := calls.in
				calls.later = append(calls.later, func() error {
					l, err := alias(d, e)
					if l != "" {
						out.add("alias "+n, l, in)
					}
					return err
				})
			}
			continue
		case dwarf.TagTemplateTypeParameter:
			t, err := unnamed(d, e)
			if err != nil {
				return err
			}
			if t != nil {
				calls.later = append(calls.later, func() error {
					if calls.passed[t.Offset] {
						return nil
					}
					calls.passed[t.Offset] = true
					l, err := describe(d, t)
					out.add("an (unnamed struct)", l, "")
					return err
				})
			}
			continue
		case dwarf.TagEnumerationType:
			if name != "" {
				d.enums[e.Offset], d.places[e.Offset] = scope+name, calls.in
			}
			if e.Children {
				r.SkipChildren()
			}
			continue
		case dwarf.TagNamespace:
			inner += name + "::"
		case dwarf.TagSubprogram:
			if name != "" && calls.in == "" && !calls.member {
				calls.later = append(calls.later, func() error { calls.note(e, name, "", true); return nil })
			}
			calls.member = false
			spec, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
			symbol := calls.symbol(e)
			// clang gives all functions of a coroutine the name of the one that begins it.
			at, code := e.Val(dwarf.AttrLowpc).(uint64)
			if of, _ := obj.Coroutine(calls.objects.names[at]); code && of == "" {
				calls.later = append(calls.later, func() error { return function(d, e, symbol, in, out) })
			}
			if ok && symbol != "" {
				calls.body[spec] = append(calls.body[spec], symbol)
			}
			if ok && name == "" { // a member function: the name is with its declaration
				m := d.Reader()
				m.Seek(spec)
				if decl, err := m.Next(); err == nil && decl != nil {
					if name, _ = decl.Val(dwarf.AttrLinkageName).(string); name == "" {
						name, _ = decl.Val(dwarf.AttrName).(string)
					}
					name = mangle.Plain(name)
				}
			}
			if isCall(name) && symbol == "" {
				if symbol, err = calls.copied(d, e); err != nil {
					return err
				}
				if symbol != "" {
					if !ok {
						spec = e.Offset
					}
					calls.body[spec] = append(calls.body[spec], symbol)
				}
			}
			if isCall(name) && symbol != "" {
				inner = symbol + "::"
			} else {
				inner += plain(name) + "::"
			}
			switch {
			case symbol == "" && name == "" && e.Val(dwarf.AttrAbstractOrigin) == nil:
				calls.in = nowhere
			case symbol == "":
				calls.in = strings.TrimSuffix(inner, "::")
			default:
				calls.in, calls.functions[symbol] = symbol, inner
				calls.begins[symbol] = calls.place(e, 0)
			}
		case dwarf.TagCompileUnit:
			calls.dir, _ = e.Val(dwarf.AttrCompDir).(string)
			if made, _ := e.Val(dwarf.AttrProducer).(string); made != "" {
				out[Compiler] = version(made)
				if strings.HasPrefix(made, "GNU C++") {
					out[Cxx] = "yes"
				}
			}
			calls.files = files(d.Data, e)
		case dwarf.TagLexDwarfBlock:
		case dwarf.TagVariable, dwarf.TagMember:
			if e.Tag == dwarf.TagMember || e.Val(dwarf.AttrDeclaration) != nil {
				calls.declared[e.Offset] = declaration{scope, e}
			} else {
				calls.later = append(calls.later, func() error { return calls.variable(d, e, scope, name, in, out) })
			}
			if e.Children {
				r.SkipChildren()
			}
			continue
		default:
			if e.Children {
				r.SkipChildren()
			}
			continue
		}
		if e.Children {
			if err := walk(d, r, inner, out, calls); err != nil {
				return err
			}
		}
		calls.in, calls.member = in, member
	}
}

// function describes how a function is called.
func function(d *data, e *dwarf.Entry, symbol, in string, out Types) error {
	decl, r := e, d.Reader()
	if at, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset); ok {
		r.Seek(at)
		var err error
		if decl, err = r.Next(); err != nil || decl == nil {
			return err
		}
	}
	name, _ := decl.Val(dwarf.AttrName).(string)
	if strings.HasPrefix(symbol, "_Z") { // in C++; gcc has no linkage name for a static function
		name = symbol
	}
	for _, v := range []any{decl.Val(dwarf.AttrLinkageName), e.Val(dwarf.AttrLinkageName)} {
		if s, ok := v.(string); ok && s != "" {
			name = mangle.Plain(s)
		}
	}
	if name == "" {
		return nil
	}
	how, err := signature(d, decl, e, 0)
	if err != nil {
		return err
	}
	out.add("function "+name, how, in)
	return nil
}

// signature describes how a function is called. decl has its result, and e its
// parameters.
func signature(d *data, decl, e *dwarf.Entry, depth int) (string, error) {
	// An enum that is only passed on isn't in memory.
	quiet := *d
	d, quiet.stored, quiet.has, quiet.found = &quiet, Types{}, map[string]bool{}, nil
	how, err := passed(d, decl, depth)
	if err != nil {
		return "", err
	}
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for e.Children {
		c, err := r.Next()
		if err != nil {
			return "", err
		}
		if c == nil || c.Tag == 0 {
			break
		}
		switch c.Tag {
		case dwarf.TagFormalParameter:
			t, err := passed(d, c, depth)
			if err != nil {
				return "", err
			}
			how += ", " + t
		case dwarf.TagUnspecifiedParameters:
			how += ", ..."
		}
		if c.Children {
			r.SkipChildren()
		}
	}
	return how, nil
}

// static reports whether a variable's location is a fixed address or a
// thread-local, and not a place on the stack.
func static(loc []byte) bool {
	const addr, addrx, tls, gnuTLS = 0x03, 0xa1, 0x9b, 0xe0
	if len(loc) == 0 {
		return false
	}
	last := loc[len(loc)-1]
	return loc[0] == addr || loc[0] == addrx || last == tls || last == gnuTLS
}

// describe lists a type's size and its members' names, offsets and types.
// A member's own struct type is named, not expanded: it has its own entry.
func describe(d *data, e *dwarf.Entry) (string, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "size %v", e.Val(dwarf.AttrByteSize))
	aligned := func(e *dwarf.Entry) {
		if n := e.Val(dwarf.AttrAlignment); n != nil {
			fmt.Fprintf(&sb, " aligned %v", n)
		}
	}
	aligned(e)
	if !e.Children {
		return sb.String(), nil
	}
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for {
		m, err := r.Next()
		if err != nil {
			return "", err
		}
		if m == nil || m.Tag == 0 {
			return sb.String(), nil
		}
		if at := m.Val(dwarf.AttrDataMemberLoc); m.Tag == dwarf.TagInheritance || m.Tag == dwarf.TagMember && (at != nil || m.Val(dwarf.AttrDataBitOffset) != nil || e.Tag == dwarf.TagUnionType) {
			t, err := typeName(d, m, false, 0)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&sb, "; %v %v @%v bits %v@%v", t, m.Val(dwarf.AttrName), at, m.Val(dwarf.AttrBitSize), cmp.Or(m.Val(dwarf.AttrDataBitOffset), m.Val(dwarf.AttrBitOffset)))
			aligned(m)
		}
		if m.Children {
			r.SkipChildren()
		}
	}
}

// unnamed returns the struct, class or union without a name of its own that a
// typedef or a template's argument stands for, or nil. Lambdas don't count.
func unnamed(d *data, e *dwarf.Entry) (*dwarf.Entry, error) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return nil, nil
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil || t.Val(dwarf.AttrName) != nil || t.Val(dwarf.AttrSignature) != nil || t.Tag != dwarf.TagStructType && t.Tag != dwarf.TagClassType && t.Tag != dwarf.TagUnionType {
		return nil, err
	}
	for t.Children {
		m, err := r.Next()
		if err != nil {
			return nil, err
		}
		if m == nil || m.Tag == 0 {
			break
		}
		if n, _ := m.Val(dwarf.AttrName).(string); m.Tag == dwarf.TagSubprogram && isCall(n) {
			return nil, nil
		}
		if m.Children {
			r.SkipChildren()
		}
	}
	return t, nil
}

// passed names the type of a parameter or result. A signed integer is passed in
// the same way as an unsigned one, unless it's smaller than a register.
func passed(d *data, e *dwarf.Entry, depth int) (string, error) {
	n, err := typeName(d, e, true, depth)
	name, size, _ := strings.Cut(n, "/")
	word := func(w string) bool { return w == "int" || w == "long" || w == "unsigned" || w == "signed" }
	if words := strings.Fields(name); (size == "4" || size == "8") && !slices.ContainsFunc(words, func(w string) bool { return !word(w) }) {
		return "integer/" + size, err
	}
	return n, err
}

// typeName names the type of an entry. behind means behind a pointer, where
// const doesn't matter.
func typeName(d *data, e *dwarf.Entry, behind bool, depth int) (string, error) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok && e.Val(dwarf.AttrType) != nil {
		return "?", nil // in a unit of its own (-fdebug-types-section)
	} else if !ok {
		return "void", nil
	}
	if n := d.named[off]; n != "" { // it has an entry of its own
		return n, nil
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil {
		return "?", err
	}
	if t.Val(dwarf.AttrSignature) != nil {
		return "?", nil
	}
	if t.Tag == dwarf.TagEnumerationType {
		if err := d.store(t, e); err != nil {
			return "", err
		}
	}
	if name, _ := t.Val(dwarf.AttrName).(string); name != "" && t.Tag != dwarf.TagTypedef {
		return fmt.Sprintf("%s/%v", plain(name), t.Val(dwarf.AttrByteSize)), nil
	}
	if depth > 16 {
		return "...", nil
	}
	switch t.Tag {
	case dwarf.TagTypedef: // another name for the same layout
		return typeName(d, t, behind, depth+1)
	case dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagRestrictType:
		if behind {
			return typeName(d, t, behind, depth+1)
		}
	case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
		l, err := describe(d, t)
		return "{" + l + "}", err
	case dwarf.TagArrayType:
		el, err := typeName(d, t, behind, depth+1)
		if err != nil {
			return "", err
		}
		first, more := dimensions(r, t)
		return el + first + more, nil
	case dwarf.TagSubroutineType:
		how, err := signature(d, t, t, depth+1)
		return fmt.Sprintf("%v(%s)", t.Tag, how), err
	}
	behind = behind || t.Tag == dwarf.TagPointerType || t.Tag == dwarf.TagReferenceType || t.Tag == dwarf.TagRvalueReferenceType
	in, err := typeName(d, t, behind, depth+1)
	return fmt.Sprintf("%v(%s)", t.Tag, in), err
}

// table names a constant array without the number of its elements: a longer or
// shorter one gets a new place, like any constant with a new value.
func table(d *data, e *dwarf.Entry, name string, loose bool) (string, error) {
	r, constant := d.Reader(), false
	for range 16 {
		off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			break
		}
		r.Seek(off)
		t, err := r.Next()
		if err != nil || t == nil {
			return name, err
		}
		switch t.Tag {
		case dwarf.TagTypedef:
		case dwarf.TagConstType:
			constant = true
		case dwarf.TagArrayType:
			el, err := typeName(d, t, false, 0)
			if err != nil {
				return name, err
			}
			first, more := dimensions(r, t)
			if constant = constant || strings.HasPrefix(el, dwarf.TagConstType.String()+"("); constant && loose {
				return "constant " + el + "[]" + more, nil
			} else if constant {
				return name, nil
			}
			return el + array + first + more, nil
		default:
			return name, nil
		}
		e = t
	}
	return name, nil
}

const array = " of "

// Longer lists the symbols of arrays that only have another number of elements now.
func Longer(old, new Types) (out []string) {
	for n, l := range new {
		if symbol, ok := strings.CutPrefix(n, "array "); ok && IsLonger(old[n], l) {
			out = append(out, symbol)
		}
	}
	slices.Sort(out)
	return out
}

// IsLonger reports whether two types are the same but for the number of elements of an array.
func IsLonger(old, new string) bool {
	el, was, ok := strings.Cut(old, array+"[")
	same, is, still := strings.Cut(new, array+"[")
	if !ok || !still || el != same || old == new || strings.Contains(old+new, "\n") {
		return false
	}
	_, was, _ = strings.Cut(was, "]")
	_, is, _ = strings.Cut(is, "]")
	was, in, _ := strings.Cut(was, "\t")
	is, now, _ := strings.Cut(is, "\t")
	return was == is && in == now
}

// dimensions names the sizes of an array, of which r reads the children.
func dimensions(r *dwarf.Reader, t *dwarf.Entry) (first, more string) {
	for t.Children {
		c, err := r.Next()
		if err != nil || c == nil || c.Tag == 0 {
			break
		}
		n := fmt.Sprintf("[%v,%v]", c.Val(dwarf.AttrCount), c.Val(dwarf.AttrUpperBound))
		if first == "" {
			first = n
		} else {
			more += n
		}
	}
	return first, more
}

// Type is the type of a variable with everything in it.
type Type struct {
	Name     string
	Size     int64    // or 0 if the debug information doesn't tell
	enums    []string // the values of each one in it
	class    string   // describes it, with these enums
	within   []string
	declared bool   // nothing else is known about the class
	parts    []Type // of the class
}

// Same reports whether a value of one means the same as the other. What only
// one of them tells about a class doesn't count, as in Changed.
func (t Type) Same(o Type) bool {
	like := func(a, b string) bool { return Renumbered(a, b, false) == "" }
	if !agree(t.Name, o.Name) || t.Size != o.Size && t.Size != 0 && o.Size != 0 || !slices.EqualFunc(t.enums, o.enums, like) {
		return false
	}
	return t.declared || o.declared || agree(t.class, o.class) && slices.EqualFunc(t.within, o.within, like) && slices.EqualFunc(t.parts, o.parts, Type.Same)
}

var sizes = regexp.MustCompile(`/(\d+|<nil>)`)

// agree compares the names of types. The size is missing for a class that is
// only declared.
func agree(a, b string) bool {
	if a == b {
		return true
	}
	x, y := sizes.FindAllString(a, -1), sizes.FindAllString(b, -1)
	return slices.Equal(sizes.Split(a, -1), sizes.Split(b, -1)) &&
		slices.EqualFunc(x, y, func(m, n string) bool { return m == n || m == "/<nil>" || n == "/<nil>" })
}

func TypeOf(d *dwarf.Data, e *dwarf.Entry) (t Type, err error) {
	t, err = whole(d, e, 0)
	t.Size = sizeOf(d, e, 0)
	return t, err
}

// whole names an entry's type and describes the structs in it.
func whole(file *dwarf.Data, e *dwarf.Entry, depth int) (t Type, err error) {
	d := &data{Data: file, found: &t.enums}
	if t.Name, err = typeName(d, e, false, 0); err != nil {
		return t, err
	} else if depth > 64 {
		return t, fmt.Errorf("%s is inside itself", t.Name)
	}
	r := d.Reader()
	for {
		off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return t, nil
		}
		r.Seek(off)
		if e, err = r.Next(); err != nil || e == nil {
			return t, err
		}
		switch e.Tag {
		case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType, dwarf.TagPtrToMemberType:
			return t, nil // to something that stays where it is
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			if t.declared = e.Val(dwarf.AttrDeclaration) != nil; t.declared {
				return t, nil
			}
			d.found = &t.within
			if t.class, err = describe(d, e); err != nil || !e.Children {
				return t, err
			}
			for {
				m, err := r.Next()
				if err != nil {
					return t, err
				}
				if m == nil || m.Tag == 0 {
					return t, nil
				}
				if m.Tag == dwarf.TagInheritance || m.Tag == dwarf.TagMember && (m.Val(dwarf.AttrDataMemberLoc) != nil || e.Tag == dwarf.TagUnionType) {
					part, err := whole(file, m, depth+1)
					if err != nil {
						return t, err
					}
					t.parts = append(t.parts, part)
				}
				if m.Children {
					r.SkipChildren()
				}
			}
		}
	}
}

func sizeOf(d *dwarf.Data, e *dwarf.Entry, depth int) int64 {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok || depth > 16 {
		return 0
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil {
		return 0
	}
	if n, ok := t.Val(dwarf.AttrByteSize).(int64); ok {
		return n
	}
	switch t.Tag {
	case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType:
		return int64(d.Reader().AddressSize())
	case dwarf.TagArrayType:
		n := sizeOf(d, t, depth+1)
		for t.Children {
			c, err := r.Next()
			if err != nil || c == nil || c.Tag == 0 {
				break
			}
			if count, ok := c.Val(dwarf.AttrCount).(int64); ok {
				n *= count
			} else if upper, ok := c.Val(dwarf.AttrUpperBound).(int64); ok {
				n *= upper + 1
			} else {
				return 0
			}
		}
		return n
	}
	return sizeOf(d, t, depth+1)
}
