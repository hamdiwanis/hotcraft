package record

import (
	"slices"
	"strings"
)

// kept are the starts of the variables that change what a compiler makes, or
// where a wrapper finds one. NIX_CONFIG can have a password.
var kept = []string{
	"CPATH=", "C_INCLUDE_PATH=", "CPLUS_INCLUDE_PATH=", "OBJC_INCLUDE_PATH=", "OBJCPLUS_INCLUDE_PATH=",
	"COMPILER_PATH=", "GCC_EXEC_PREFIX=", "SOURCE_DATE_EPOCH=", "CCC_OVERRIDE_OPTIONS=", "CCC_ADD_ARGS=",
	"SDKROOT=", "DEVELOPER_DIR=", "TOOLCHAINS=", "MACOSX_DEPLOYMENT_TARGET=", "IPHONEOS_DEPLOYMENT_TARGET=",
	"CCACHE_COMPILER=", "CCACHE_PATH=", "CCACHE_PREFIX=",
	"NIX_CFLAGS_", "NIX_CXXSTDLIB_", "NIX_LDFLAGS", "NIX_CC=", "NIX_CC_", "NIX_BINTOOLS", "NIX_HARDENING_ENABLE", "NIX_ENFORCE_", "NIX_STORE=", "NIX_BUILD_TOP=", "NIX_APPLE_SDK_VERSION",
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

// Environment returns the variables that change what a compiler makes, but for PATH.
func Environment(env []string) []string {
	return slices.DeleteFunc(relevant(env), func(v string) bool { return strings.HasPrefix(v, inPath) })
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
		for i := range p.Compiles {
			p.Compiles[i].Env = relevant(p.Compiles[i].Env) // an earlier hcc kept more
		}
	}
	return m
}
