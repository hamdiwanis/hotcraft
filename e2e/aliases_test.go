package e2e

import (
	"os"
	"runtime"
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
	form := "-gdwarf64"
	if runtime.GOOS == "darwin" {
		form = "-gdwarf-4" // Mach-O has no 64-bit form
	}
	a := buildAliases(t, form)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("main.cpp", "->b;", "->b + 10;"), "inside()")
	a.want(a.next(), "first", "5", "count", "7", "inside", "16")
	a.refused(a.edit("main.cpp", "struct P1 { int a, b; }", "struct P1 { int b, a; }"), "the layout of P1 changed")
}

// gcc names every use of an alias template the same.
func TestAliasTemplates(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"text.h": `#pragma once
template <bool Is, class T, class F> struct choice { using type = T; };
template <class T, class F> struct choice<false, T, F> { using type = F; };

template <bool Is, class T, class F>
using choice_t = typename choice<Is, T, F>::type;

struct Few { int at[4]; int n; };
struct Many { long n; int *at; };

template <int N> struct Args {
  template <int M> using store = choice_t<(M > 1), Many, Few>;
  store<N> all;
  long sum() { return all.n + (long)sizeof(all); }
};

template <class... T> long total(T... each) {
  Args<sizeof...(T)> args{};
  args.all.n = (each + ...);
  return args.sum();
}
`, "main.cpp": `#include <stdio.h>
#include <unistd.h>
#include "text.h"

int f() { return total(5); }

int main() {
  for (int tick = 1;; tick++) {
    printf("tick=%d f=%d\n", tick, f());
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(string) []string { return []string{"-g", "-O0", "-std=c++17"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	a.want(first, "f", "25")
	said := a.edit("main.cpp", "total(5)", "total(5, 6)")
	if a.blind(said) {
		return
	}
	a.patched(said, "f()")
	a.want(a.next(), "f", "27")
	a.patched(a.edit("main.cpp", "total(5, 6)", "total(5) + total(5, 6)"), "f()")
	a.want(a.next(), "f", "52", "pid", first["pid"])
	a.refused(a.edit("text.h", "(M > 1)", "(M > 2)"), "the layout of Args<2> changed")
}

// The files that have the aliases were changed too, but not what they say of them.
func TestAliasTemplatesInChangedFiles(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"text.h": `#pragma once
template <class T> struct Box { T *at; };
template <class T> struct Pack { T *at; long n; };
template <class T> using In = Box<T>;
struct Few { int n = 1; };
struct Many { long a = 0, n = 2; };
`, "main.cpp": `#include <memory>
#include <stdio.h>
#include <unistd.h>
#include "text.h"
template <class T> using Own = std::unique_ptr<T>;
static void *kept;

int f() {
  if (!kept) kept = new In<Few>{new Few};
  Own<Few> own(new Few);
  In<Few> *box = static_cast<In<Few> *>(kept);
  return own->n + box->at->n;
}

int main() {
  for (int tick = 1;; tick++) {
    printf("tick=%d f=%d\n", tick, f());
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(string) []string { return []string{"-g", "-O0", "-std=c++17"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "f", "2")
	for _, s := range []struct {
		file, value string
		edit        []string
	}{
		{"main.cpp", "4", []string{"return own", "Own<Many> more(new Many);\n  return more->n + own"}},
		{"main.cpp", "4", []string{"Own<Many> more(new Many)", "Own<Many[]> more(new Many[1])", "more->n", "more[0].n"}},
		{"text.h", "4", []string{"long a = 0", "long a = 3"}},
		{"main.cpp", "6", []string{"return more", "Many m;\n  In<Many> in{&m};\n  return in.at->n + more"}},
		{"main.cpp", "4", []string{"In<Many> in{&m};\n  return in.at->n", "return 0"}},
		{"main.cpp", "4", []string{"unique_ptr", "shared_ptr", "Own<Few> own(new Few);\n  ", "", "Own<Many[]> more(new Many[1]);\n  ", "", "more[0].n + own->n", "3"}},
	} {
		said := a.edit(s.file, s.edit...)
		if a.blind(said) {
			return
		}
		a.patched(said, "*")
		a.want(a.next(), "f", s.value)
	}
	// The program may still have an object of the time when it was a unique_ptr.
	a.refused(a.edit("main.cpp", "return 0", "Own<Few> own(new Few);\n  return own->n"), "Own")
	a.refused(a.edit("text.h", "using In = Box<T>", "using In = Pack<T>"), "stands for another type now: Pack<Few>, and not Box<Few>")
	a.want(a.next(), "f", "4")
}
