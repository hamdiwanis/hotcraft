// Package apart changes a preprocessed C++ file so that the compiler makes a
// function of its own for what sets up some of the globals. gcc has only one
// for all of a file, but another one for each init_priority.
package apart

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Var is a global to set up apart from the others.
type Var struct {
	Name  string
	File  string
	Line  int
	Class bool // of class type, or an array of that; only these can have an init_priority
}

type edit struct {
	from, to int
	text     func(n int) string // n counts the variables
}

const box = `template <class T> struct hotcraft_plain { typedef T type; }; ` +
	`template <class T> struct hotcraft_plain<const T> { typedef T type; }; ` +
	`template <class T, T *p> struct hotcraft_box { hotcraft_box(T v) { *const_cast<typename hotcraft_plain<T>::type *>(p) = v; } };` + "\n"

// Mark gives the variables the init_priorities from first on, in their order
// in the file. dir is where the file was compiled.
func Mark(src, dir string, vars []Var, first int) (string, error) {
	var edits []edit
	lines := index(src, dir)
	boxes := map[string]int{}
	for _, v := range vars {
		at := find(src, lines[place{filepath.Clean(v.File), v.Line}], v.Name)
		if at < 0 {
			return "", fmt.Errorf("%s:%d doesn't have %s", v.File, v.Line, v.Name)
		}
		value := at + len(src[at:]) - len(strings.TrimLeft(src[at:], " \t\n"))
		if from := len(strings.TrimRight(src[:at-len(v.Name)], " \t\n")) - len("auto"); from >= 0 && src[from:from+4] == "auto" && src[value] == '=' {
			to := end(src, value)
			if to < 0 || lambda(src[value+1:to]) {
				return "", fmt.Errorf("the type of %s is auto", v.Name)
			}
			typ := "hotcraft_plain<__typeof__(" + strings.ReplaceAll(src[value+1:to], "\n", " ") + ")>::type"
			edits = append(edits, edit{from, from + 4, func(int) string { return typ }})
		}
		priority := func(n int) string { return fmt.Sprintf(" [[gnu::init_priority(%d)]] ", n) }
		if v.Class {
			edits = append(edits, edit{at, at, priority})
			continue
		}
		if value == len(src) || !strings.ContainsRune("=({", rune(src[value])) {
			if value < len(src) && src[value] == ';' {
				continue // it has no initial value
			}
			return "", fmt.Errorf("%s isn't a simple variable", v.Name)
		}
		if end(src, value) < 0 {
			return "", fmt.Errorf("%s is declared together with others", v.Name)
		}
		// The next save has to find the same code, whatever else is new then.
		name := "hotcraft_box_" + v.Name
		if boxes[v.Name]++; boxes[v.Name] > 1 {
			name += fmt.Sprint("_", boxes[v.Name])
		}
		edits = append(edits, edit{at, at, func(n int) string {
			return fmt.Sprintf("; static ::hotcraft_box<__typeof__(%s), &%s> %s%s", v.Name, v.Name, name, priority(n))
		}})
	}
	slices.SortFunc(edits, func(a, b edit) int { return a.from - b.from })
	var out strings.Builder
	out.WriteString(box)
	from, n := 0, first
	for _, e := range edits {
		out.WriteString(src[from:e.from] + e.text(n))
		if from = e.to; e.from == e.to {
			n++
		}
	}
	return out.String() + src[from:], nil
}

// lambda reports whether an expression may have one. Each one written is of
// another type.
func lambda(expr string) bool {
	before := byte('=')
	for i := 0; i < len(expr); i++ {
		c := expr[i]
		if c == '[' && !letter(before) && before != ')' && before != ']' && (before < '0' || before > '9') {
			return true
		}
		if c != ' ' && c != '\n' && c != '\t' {
			before = c
		}
	}
	return false
}

type place struct {
	file string
	line int
}

type span struct{ from, to int }

// index finds the text of each source line.
func index(src, dir string) map[place][]span {
	out := map[place][]span{}
	var at place
	for from := 0; from < len(src); {
		to := len(src)
		if i := strings.IndexByte(src[from:], '\n'); i >= 0 {
			to = from + i + 1
		}
		if p, ok := marker(src[from:to], dir); ok {
			at = p
		} else {
			out[at] = append(out[at], span{from, to})
			at.line++
		}
		from = to
	}
	return out
}

// marker reads a line such as: # 12 "main.cpp" 2
func marker(line, dir string) (place, bool) {
	n, rest, ok := strings.Cut(strings.TrimPrefix(line, "# "), " ")
	l, err := strconv.Atoi(n)
	if !ok || err != nil || !strings.HasPrefix(line, "# ") {
		return place{}, false
	}
	q, err := strconv.QuotedPrefix(rest)
	if err != nil {
		return place{}, false
	}
	file, _ := strconv.Unquote(q)
	if !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	return place{filepath.Clean(file), l}, true
}

// find returns the end of a name in the lines, or -1.
func find(src string, lines []span, name string) int {
	for _, l := range lines {
		for i := l.from; i < l.to; i++ {
			switch c := src[i]; {
			case c == '"' || c == '\'':
				i = quoted(src, i)
			case letter(c):
				from := i
				for i < l.to && (letter(src[i]) || src[i] >= '0' && src[i] <= '9') {
					i++
				}
				if src[from:i] == name {
					return i
				}
				i--
			}
		}
	}
	return -1
}

func letter(c byte) bool { return c == '_' || c|0x20 >= 'a' && c|0x20 <= 'z' || c >= 0x80 }

// quoted returns the end of a string or character.
func quoted(src string, i int) int {
	for q := src[i]; ; {
		if i++; i >= len(src) || src[i] == q || src[i] == '\n' {
			return i
		}
		if src[i] == '\\' {
			i++
		}
	}
}

// end returns where the semicolon after an initial value is. It is -1 if there
// is a comma: another variable follows.
func end(src string, i int) int {
	depth := 0
	for ; i < len(src); i++ {
		switch src[i] {
		case '"', '\'':
			if src[i-1] == 'R' {
				return -1 // not worth reading
			}
			i = quoted(src, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				return -1
			}
		case ';':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
