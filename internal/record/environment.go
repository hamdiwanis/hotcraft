package record

import (
	"slices"
	"strings"
)

// kept are the starts of the variables that change what a compiler makes, or
// where a wrapper finds one.
var kept = []string{
	"CPATH=", "C_INCLUDE_PATH=", "CPLUS_INCLUDE_PATH=", "OBJC_INCLUDE_PATH=", "OBJCPLUS_INCLUDE_PATH=",
	"COMPILER_PATH=", "GCC_EXEC_PREFIX=", "SOURCE_DATE_EPOCH=", "CCC_OVERRIDE_OPTIONS=", "CCC_ADD_ARGS=",
	"SDKROOT=", "DEVELOPER_DIR=", "TOOLCHAINS=", "MACOSX_DEPLOYMENT_TARGET=", "IPHONEOS_DEPLOYMENT_TARGET=",
	"CCACHE_COMPILER=", "CCACHE_PATH=", "CCACHE_PREFIX=", "NIX_",
	inPath,
}

const inPath = "PATH="

// recorder is the library with the list.
func recorder() []byte {
	return slices.Concat([]byte(`#define KEPT "`+strings.Join(kept, `", "`)+"\"\n"), library)
}

func relevant(env []string) []string {
	out := []string{}
	for _, v := range env {
		if slices.ContainsFunc(kept, func(k string) bool { return strings.HasPrefix(v, k) }) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// within returns a command that runs in the environment of the build. Only a
// compiler that was found by its name needs the build's PATH.
func (c *compile) within(own []string) []string {
	name := func(v string) string { n, _, _ := strings.Cut(v, "="); return n }
	has := func(env []string, n string) bool {
		return slices.ContainsFunc(env, func(v string) bool { return name(v) == n })
	}
	var without, with []string
	for _, v := range relevant(own) {
		if n := name(v); !has(c.Env, n) && n != name(inPath) {
			without = append(without, "-u", n)
		}
	}
	for _, v := range c.Env {
		if !slices.Contains(own, v) {
			with = append(with, v)
		}
	}
	if len(without)+len(with) == 0 {
		return slices.Clone(c.Args)
	}
	return slices.Concat([]string{"env"}, without, with, c.Args)
}

func (m made) usable() made {
	for path, p := range m {
		if slices.ContainsFunc(p.Compiles, func(c compile) bool { return c.Env == nil }) {
			delete(m, path) // recorded before there was one
		}
	}
	return m
}
