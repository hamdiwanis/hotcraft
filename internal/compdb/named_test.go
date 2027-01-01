package compdb

import (
	"slices"
	"testing"
)

func TestNamed(t *testing.T) {
	names, whole := Named([]byte(`#include <vector>
  #  include "a b/c.h" // <no>
#include_next<limits.h>
#import "d.h"
#include <vector>
#if defined(__has_include) && __has_include(<opt.h>) || \
	__has_include ( "own.h" )
int include = 1; // #include "comment.h"
#define A "#include"
#include "last.h"`))
	want := []string{"<vector", `"a b/c.h`, "<limits.h", `"d.h`, "<opt.h", `"own.h`, `"last.h`}
	if !slices.Equal(names, want) || !whole {
		t.Errorf("%q %v, want %q", names, whole, want)
	}
	for _, s := range []string{"#include FT_FREETYPE_H\n", "#if __has_include(NAME)\n"} {
		if _, whole := Named([]byte(s)); whole {
			t.Errorf("%q: the name isn't known", s)
		}
	}
	for s, want := range map[string]bool{
		"#include <a.h>\n": false, "#include FT_FREETYPE_H\n": true, "#include NAME(x)\n#include <b.h>\n": true,
		"#if __has_include(NAME)\n": false, "#include NAME\n#if __has_include(NAME)\n": false, "#include NAME\n#incl\\\nude <a.h>\n": false,
		"#include /* one\n */ NAME\n": false, "#embed NAME\n": false,
	} {
		if got := ByMacro([]byte(s)); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
	e := Entry{Dir: "/p/build", Args: []string{"cc", "-I../inc", "-isystem", "/lib", "-iquote", "q", "-include", "f.h", "a.c"}}
	if got, names := e.Search(); !slices.Equal(got[:3], []string{"/p/build/q", "/p/inc", "/lib"}) || !slices.Equal(names, []string{`"f.h`}) {
		t.Errorf("searches %q for %q", got, names)
	}
}
