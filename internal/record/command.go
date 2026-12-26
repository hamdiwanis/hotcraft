package record

import (
	"cmp"
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type command struct {
	path string
	dir  string
	args []string
	env  []string
}

const (
	text     = 1 << 31 // marks the contents of the response file that the argument before names
	variable = 1 << 30
)

// lib/record.c writes the same format.
func (c *command) encode() []byte {
	b := make([]byte, 4)
	add := func(s string, mark uint32) {
		b = binary.NativeEndian.AppendUint32(b, uint32(len(s))|mark)
		b = append(b, s...)
	}
	add(c.path, 0)
	add(c.dir, 0)
	for _, v := range c.env {
		add(v, variable)
	}
	for _, a := range c.args {
		add(a, 0)
		if file, ok := strings.CutPrefix(a, "@"); ok {
			if fi, err := os.Stat(file); err == nil && fi.Mode().IsRegular() {
				if t, err := os.ReadFile(file); err == nil {
					add(string(t), text)
				}
			}
		}
	}
	binary.NativeEndian.PutUint32(b, uint32(len(b)-4))
	return b
}

func commands(log []byte) []*command {
	next := func(b *[]byte) (string, uint32, bool) {
		if len(*b) < 4 {
			return "", 0, false
		}
		n := binary.NativeEndian.Uint32(*b)
		mark := n & (text | variable)
		if n &^= mark; int64(n) > int64(len(*b)-4) {
			return "", 0, false
		}
		s := string((*b)[4 : 4+n])
		*b = (*b)[4+n:]
		return s, mark, true
	}
	var out []*command
	for {
		one, _, ok := next(&log)
		if !ok {
			return out
		}
		b := []byte(one)
		c := &command{env: []string{}}
		c.path, _, _ = next(&b)
		c.dir, _, _ = next(&b)
		for {
			s, mark, ok := next(&b)
			if !ok {
				break
			}
			if mark == variable {
				c.env = append(c.env, s)
				continue
			}
			if n := len(c.args); mark != 0 && n > 0 {
				c.args = append(c.args[:n-1], expand(s, c.dir, 0)...)
				continue
			}
			c.args = append(c.args, s)
		}
		if len(c.args) > 0 {
			out = append(out, c)
		}
	}
}

// expand splits the text of a response file like gcc and clang do.
func expand(s, dir string, depth int) []string {
	var out []string
	var w strings.Builder
	in, quote := false, byte(0)
	end := func() {
		if !in {
			return
		}
		a := w.String()
		w.Reset()
		in = false
		if file, ok := strings.CutPrefix(a, "@"); ok && depth < 10 {
			if t, err := os.ReadFile(abs(dir, file)); err == nil {
				out = append(out, expand(string(t), dir, depth+1)...)
				return
			}
		}
		out = append(out, a)
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			i++
			w.WriteByte(s[i])
			in = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			w.WriteByte(c)
		case c == '\'' || c == '"':
			quote, in = c, true
		case strings.IndexByte(" \t\r\n\v\f", c) >= 0:
			end()
		default:
			w.WriteByte(c)
			in = true
		}
	}
	end()
	return out
}

func abs(dir, path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

var (
	compilers = regexp.MustCompile(`^(.+-)?(cc|c\+\+|gcc|g\+\+|clang|clang\+\+|c89|c99|icx|icpx)(-mp)?(-\d[\d.]*)?$`)
	wrappers  = regexp.MustCompile(`^(ccache|sccache|distcc|icecc)$`)
	archivers = regexp.MustCompile(`^(.+-)?ar(-mp)?(-\d[\d.]*)?$`)
	linkers   = regexp.MustCompile(`^(.+-)?(ld|ld\.\w+|mold)(-\d[\d.]*)?$`)
	copiers   = regexp.MustCompile(`^(cp|mv|ln|install|(.+-)?objcopy)$`)
)

func known(name string) bool {
	return compilers.MatchString(name) || wrappers.MatchString(name) || archivers.MatchString(name) || linkers.MatchString(name) || name == "libtool" || name == "cp" || name == "mv"
}

type product struct {
	Compiles []compile `json:",omitempty"` // a program can have several
	In       []string  `json:",omitempty"` // the objects and libraries in it
	Linked   bool      `json:",omitempty"` // not an object file
	Shared   bool      `json:",omitempty"`
	Header   string    `json:",omitempty"` // that was precompiled

	// If the file isn't like this any more, another build made it again.
	Size, Changed int64

	path string
	adds bool // to what was in it
	rank int  // the highest command for a file is the build's own
}

type compile struct {
	Dir    string
	Source string
	Args   []string
	Env    []string // of the variables that count
}

const (
	guessed = iota // a program that isn't known, or one that compilers start
	direct         // a compiler
	wrapped        // something like ccache, which starts the compiler if it has to
)

// own are the names of compilers that can't be recognised.
func (c *command) products(own []string) []*product {
	all := c.made(own)
	for _, p := range all {
		for i := range p.Compiles {
			p.Compiles[i].Env = relevant(c.env)
			if p.rank == direct {
				p.Compiles[i].Env = slices.DeleteFunc(p.Compiles[i].Env, func(v string) bool { return strings.HasPrefix(v, inPath) })
			}
		}
	}
	return all
}

func (c *command) made(own []string) []*product {
	args := slices.Clone(c.args)
	name := filepath.Base(args[0])
	if name == filepath.Base(c.path) {
		args[0] = abs(c.dir, c.path) // the build may have a PATH of its own
	}
	target := filepath.Base(real(args[0]))
	if compilers.MatchString(target) && !known(name) {
		name = target // a link with another name
	}
	switch {
	case archivers.MatchString(name):
		return archive(c.dir, args[1:])
	case linkers.MatchString(name), name == "libtool" && slices.Contains(args, "-static"):
		return compiled(c.dir, args[:1], args[1:], guessed)
	case wrappers.MatchString(name) && len(args) > 1 && !strings.HasPrefix(args[1], "-"):
		return compiled(c.dir, args[:2], args[2:], wrapped)
	case compilers.MatchString(name), slices.Contains(own, name):
		rank := direct
		if wrappers.MatchString(target) {
			rank = wrapped
		}
		return compiled(c.dir, args[:1], args[1:], rank)
	case slices.Contains(args, "-c") && slices.Contains(args, "-o"):
		first := max(1, slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }))
		p := compiled(c.dir, args[:first], args[first:], guessed)
		if len(p) == 1 && filepath.Ext(p[0].path) == ".o" {
			return p
		}
	}
	return nil
}

func (c *command) copies() map[string]string {
	if !copiers.MatchString(filepath.Base(c.args[0])) {
		return nil
	}
	files := slices.DeleteFunc(slices.Clone(c.args[1:]), func(a string) bool { return strings.HasPrefix(a, "-") })
	if len(files) < 2 {
		return nil
	}
	out := map[string]string{}
	to := abs(c.dir, files[len(files)-1])
	fi, err := os.Stat(to)
	for _, f := range files[:len(files)-1] {
		if out[abs(c.dir, f)] = to; err == nil && fi.IsDir() {
			out[abs(c.dir, f)] = filepath.Join(to, filepath.Base(f))
		}
	}
	return out
}

func archive(dir string, args []string) []*product {
	args = slices.DeleteFunc(args, func(a string) bool { return strings.HasPrefix(a, "--") })
	if len(args) < 3 || !strings.ContainsAny(args[0], "rq") {
		return nil
	}
	p := &product{path: abs(dir, args[1]), Linked: true, adds: true, rank: direct}
	for _, a := range args[2:] {
		p.In = append(p.In, abs(dir, a))
	}
	return []*product{p}
}

const (
	keepValue = iota + 1 // the next argument belongs to it
	dropValue            // the same, but leave both out
	drop
)

var options = map[string]int{}

func init() {
	for what, list := range map[int]string{
		keepValue: `-A -B -D -F -I -U -Xassembler -Xclang -Xpreprocessor --param --sysroot -arch -idirafter -iframework
			-imacros -imultilib -include -include-pch -iprefix -iquote -isysroot -isystem -ivfsoverlay -iwithprefix
			-iwithprefixbefore -mllvm -target`,
		dropValue: `-wrapper -L -T -Xlinker -bundle_loader -compatibility_version -current_version -e -exported_symbols_list
			-force_load -framework -install_name -l -rpath -u -undefined -unexported_symbols_list -weak_framework
			-weak_library -z`,
		drop: `-bundle -dynamiclib -no-pie -nodefaultlibs -nostartfiles -nostdlib -pie -r -rdynamic
			-s -shared -static -static-libgcc -static-libstdc++ -static-pie -c`,
	} {
		for _, o := range strings.Fields(list) {
			options[o] = what
		}
	}
}

func compiled(dir string, compiler, args []string, rank int) []*product {
	type input struct{ path, lang string }
	var sources []input
	var flags, in, dirs, libs []string
	out, lang, header := "", "", ""
	only, shared := false, false
	args = compdb.Quiet(args)
	for i := 0; i < len(args); i++ {
		a, value := args[i], ""
		if i+1 < len(args) {
			value = args[i+1]
		}
		switch a {
		case "-E", "-S", "-M", "-MM", "-fsyntax-only", "-cc1", "-cc1as", "-emit-llvm", "--analyze", "-###":
			return nil
		case "-c":
			only = true
		case "-shared", "-dynamiclib", "-bundle":
			shared = true
		case "-L":
			dirs = append(dirs, value)
		case "-l":
			libs = append(libs, value)
		case "-force_load", "-weak_library":
			in = append(in, abs(dir, value))
		}
		switch what := options[a]; {
		case what == drop:
		case what == dropValue:
			i++
		case what == keepValue:
			flags = append(flags, a)
			if i++; i < len(args) {
				flags = append(flags, value)
			}
		case a == "-o":
			out = value
			i++
		case a == "-x":
			lang = strings.TrimPrefix(value, "none")
			i++
		case strings.HasPrefix(a, "-x"):
			lang = strings.TrimPrefix(a[2:], "none")
		case strings.HasPrefix(a, "-o"):
			out = a[2:]
		case strings.HasPrefix(a, "-L"):
			dirs = append(dirs, a[2:])
		case strings.HasPrefix(a, "-l"):
			libs = append(libs, a[2:])
		case strings.HasPrefix(a, "-Wl,"):
			for _, l := range strings.Split(a, ",") {
				if ext := filepath.Ext(l); ext == ".a" || ext == ".o" {
					in = append(in, abs(dir, l))
				}
			}
		case strings.HasPrefix(a, "-T"):
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@"):
			flags = append(flags, a)
		case strings.HasSuffix(lang, "-header") || lang == "" && compdb.IsHeader(a):
			header, flags = a, append(flags, a)
		case lang == "c" || lang == "c++" || lang == "c++-module" || lang == "" && isSource(a):
			sources = append(sources, input{a, lang})
		case linkable(a):
			in = append(in, abs(dir, a))
		case lang == "":
			flags = append(flags, a) // most likely the value of an option that isn't in the table
		}
	}
	if header != "" && len(sources) == 0 {
		return []*product{{path: abs(dir, cmp.Or(out, header+".gch")), Header: abs(dir, header), rank: rank}}
	}
	if len(sources)+len(in) == 0 || only && len(sources) == 0 || out == os.DevNull {
		return nil
	}
	entry := func(s input) compile {
		args := append(slices.Clone(compiler), flags...)
		if s.lang != "" {
			args = append(args, "-x", s.lang)
		}
		return compile{Dir: dir, Source: abs(dir, s.path), Args: append(args, "-c", s.path)}
	}
	if !only {
		p := &product{path: abs(dir, "a.out"), In: in, Linked: true, Shared: shared, rank: rank}
		if out != "" {
			p.path = abs(dir, out)
		}
		for _, s := range sources {
			p.Compiles = append(p.Compiles, entry(s))
		}
		for _, d := range dirs {
			for _, l := range libs {
				if file, ok := strings.CutPrefix(l, ":"); ok {
					p.In = append(p.In, abs(dir, filepath.Join(d, file)))
					continue
				}
				for _, ext := range []string{".a", ".so", ".dylib"} {
					p.In = append(p.In, abs(dir, filepath.Join(d, "lib"+l+ext)))
				}
			}
		}
		return []*product{p}
	}
	var all []*product
	for _, s := range sources {
		o := out
		if o == "" {
			o = strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path)) + ".o"
		}
		c := entry(s)
		c.Args = append(c.Args, "-o", o)
		all = append(all, &product{path: abs(dir, o), Compiles: []compile{c}, rank: rank})
	}
	return all
}

func isSource(path string) bool {
	switch filepath.Ext(path) {
	case ".c", ".cc", ".cp", ".cxx", ".cpp", ".CPP", ".c++", ".C":
		return true
	}
	return compdb.IsInterface(path)
}

func linkable(path string) bool {
	switch filepath.Ext(path) {
	case ".o", ".lo", ".obj", ".a", ".so", ".dylib", ".tbd", ".ld", ".lds", ".map", ".def":
		return true
	}
	return strings.Contains(filepath.Base(path), ".so.")
}
