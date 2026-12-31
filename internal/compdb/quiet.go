package compdb

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// filter drops options from one kind of list. Some have their value behind them.
type filter struct {
	value, alone *regexp.Regexp
	next         bool
}

func whole(options ...string) *regexp.Regexp {
	return regexp.MustCompile("^(" + strings.Join(options, "|") + ")$")
}

func (f *filter) keeps(a string) bool {
	if f.next {
		f.next = false
		return false
	}
	f.next = f.value.MatchString(a)
	return !f.next && !f.alone.MatchString(a)
}

var (
	writes = whole(`-MD`, `-MMD`, `-MP`, `-MG`, `-MV`, `-M[FTQJ].+`, `--write-(user-)?dependencies`, `--print-missing-file-dependencies`,
		`--?save-(temps|stats)(=.*)?`, `-d[aADHIMNPUpx]+`, `-fdump-.*`, `-fcompare-debug.*`, `-fada-spec-parent=.*`, `--?aux-info=.*`,
		`-fstack-usage`, `-fcallgraph-info(=.*)?`, `-fopt-info.*`, `-fsave-optimization-record(=.*)?`, `-foptimization-record-.*`,
		`-ftime-trace.*`, `-fproc-stat-report.*`, `-stats-file=.*`, `-info-output-file=.*`, `-fprofile-note=.*`, `-coverage-(data|notes)-file=.*`,
		`-fdiagnostics-(format|add-output|set-output)=.*`, `-fcrash-diagnostics.*`, `-gen-reproducer.*`, `-fdeps-.*`, `-fthin-link-bitcode=.*`,
		`-fmodules-cache-path=.*`, `-index-ignore-.*`, `-emit-(extension-)?symbol-graphs?`, `--symbol-graph-dir=.*`)
	writesTo = whole(`-M[FTQJ]`, `--?serialize-diagnostics`, `-dump(base|base-ext|dir)`, `-aux-info`, `-gen-cdb-fragment-path`,
		`-index-(store|unit-output)-path`)
	clangWritesTo = whole(`-M[TQ]`, `-dependency-(file|dot)`, `-serialize-diagnostic-file`, `-diagnostic-log-file`, `-header-include-file`,
		`-opt-record-file`, `-split-dwarf-(file|output)`)
	preprocessorWritesTo = whole(`-MM?D`, `-M[FTQ]`)
	assemblerWrites      = whole(`-a[cdghilmns]*(=.*)?`, `--MD=.*`)
	assemblerWritesTo    = whole(`--MD`)
)

// Quiet drops the options, without the compiler before them, that have it
// write other files than its output. Some of them would go to the project's
// folder, over those of the build.
func Quiet(args []string) []string {
	driver := &filter{value: writesTo, alone: writes}
	clang := &filter{value: clangWritesTo, alone: writes}
	preprocessor := &filter{value: preprocessorWritesTo, alone: writes}
	assembler := &filter{value: assemblerWritesTo, alone: assemblerWrites}
	of := map[string]*filter{"-Xclang": clang, "-Xpreprocessor": preprocessor, "-Wp,": preprocessor, "-Xassembler": assembler, "-Wa,": assembler}
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		kept := []string{a}
		if f := of[a]; f != nil && i+1 < len(args) {
			i++
			if kept = append(kept, args[i]); !f.keeps(args[i]) {
				kept = nil
			}
		} else if f := of[a[:min(len(a), 4)]]; f != nil && len(a) > 4 {
			list := slices.DeleteFunc(strings.Split(a[4:], ","), func(o string) bool { return !f.keeps(o) })
			if kept = []string{a[:4] + strings.Join(list, ",")}; len(list) == 0 {
				kept = nil
			}
		} else if !driver.keeps(a) {
			kept = nil
		}
		if n := len(out); kept == nil && n > 0 && out[n-1] == "-mllvm" {
			if out = out[:n-1]; n > 1 && out[n-2] == "-Xclang" {
				out = out[:n-2]
			}
		}
		out = append(out, kept...)
	}
	return out
}

// profiled has gcc read the counts that it would find with the build's object
// file.
func (e *Entry) profiled(args []string) []string {
	made := strings.TrimSuffix(e.Object(), ".o")
	i := slices.IndexFunc(args, func(a string) bool { return a == "-fprofile-use" || strings.HasPrefix(a, "-fprofile-use=") })
	if made == "" || i < 0 {
		return args
	}
	files := []string{made}
	if _, dir, ok := strings.Cut(args[i], "="); ok {
		files = []string{filepath.Join(e.abs(dir), strings.ReplaceAll(made, "/", "#")), filepath.Join(e.abs(dir), made)}
	}
	for _, f := range files {
		if exists(f + ".gcda") {
			args[i] = "-fprofile-use"
			return append(args, "-dumpbase", f, "-Wno-error=coverage-mismatch") // an edited function has no use for its old counts
		}
	}
	return args
}
