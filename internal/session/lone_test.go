package session

import (
	"slices"
	"strings"
	"testing"
)

func TestWritten(t *testing.T) {
	all := strings.Fields("draw Foo go operator fill f main")
	for name, want := range map[string]string{
		"draw":                                        "draw",
		"draw(int)":                                   "draw",
		"(anonymous namespace)::D::go() const":        "go",
		"Foo::Foo(int)":                               "Foo",
		"Foo::~Foo()":                                 "Foo",
		"void f<int>(int)":                            "f",
		"std::map<int, Foo>* a::f<int>(Foo&)":         "f",
		"Foo::operator()(int) const":                  "operator",
		"operator<(Foo const&, Foo const&)":           "operator",
		"f[abi:cxx11](int)":                           "f",
		"fill()::{lambda(int)#2}::operator()() const": "fill",
		"fill()::{lambda()#2}::_FUN()":                "fill",
		"main::$_0::operator()(int) const":            "main",
		"main::'lambda'()::operator()() const":        "main",
		"std::vector<Foo>::push_back(Foo const&)":     "",
	} {
		if got := written(name, func(n string) bool { return slices.Contains(all, n) }); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
