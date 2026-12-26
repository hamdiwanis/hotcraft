package e2e

import (
	"os"
	"testing"
)

func buildAliases(t *testing.T, options ...string) *app {
	return buildFiles(t, map[string]string{"main.cpp": `#include <stdio.h>
#include <unistd.h>

struct P1 { int a, b; };
struct P2 { int b, a; };
struct P3 { int a, b; };
template <int N> struct Buf { int d[N]; int n; };
using Pair = P1;
using Line = Buf<4>;
static void *pair, *line;

int first() {
  if (!pair) {
    Pair *p = new Pair();
    p->a = 5, p->b = 6;
    pair = p;
  }
  return ((Pair *)pair)->a;
}

int count() {
  if (!line) {
    Line *l = new Line();
    l->n = 7;
    line = l;
  }
  return ((Line *)line)->n;
}

int inside() {
  using Own = P1;
  return static_cast<Own *>(pair)->b;
}

int main() {
  for (int tick = 1;; tick++) {
    int a = first(), n = count(), b = inside();
    printf("tick=%d first=%d count=%d inside=%d\n", tick, a, n, b);
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(string) []string { return append([]string{"-g", "-O0"}, options...) })
}

// Only a void* leads to the objects, so nothing but a name says what they are.
func TestAliasOfAnotherType(t *testing.T) {
	t.Parallel()
	a := buildAliases(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "first", "5", "count", "7", "inside", "6")
	a.refused(a.edit("main.cpp", "Pair = P1", "Pair = P2"), "Pair stands for another type now: P2, and not P1")
	a.refused(a.edit("main.cpp", "Pair = P2", "Pair = P1", "Buf<4>", "Buf<2>"), "Line stands for another type now: Buf<2>, and not Buf<4>")
	a.refused(a.edit("main.cpp", "Buf<2>", "Buf<4>", "Own = P1", "Own = P2"), "inside::Own stands for another type now: P2, and not P1")
	a.want(a.next(), "first", "5", "count", "7", "inside", "6")
	a.patched(a.edit("main.cpp", "Own = P2", "Own = P3", "->b;", "->b + 10;"), "inside()")
	a.want(a.next(), "first", "5", "count", "7", "inside", "16")
}

// clang's 64-bit form is one that Go can't read.
func TestDwarf64(t *testing.T) {
	t.Parallel()
	a := buildAliases(t, "-gdwarf64")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("main.cpp", "->b;", "->b + 10;"), "inside()")
	a.want(a.next(), "first", "5", "count", "7", "inside", "16")
	a.refused(a.edit("main.cpp", "struct P1 { int a, b; }", "struct P1 { int b, a; }"), "the layout of P1 changed")
}
