package main

import "testing"

func TestList(t *testing.T) {
	for in, want := range map[string]string{
		"c_function": "c_function",
		"label()":    "label()",
		"Cpu::draw(Cpu::cpu_info const&, std::vector<int> const&, bool)": "Cpu::draw()",
		"Shape::area() const":                             "Shape::area()",
		"std::function<int (int)>::operator()(int) const": "std::function<int (int)>::operator()",
		"draw(int (*)(int), bool)::$_2::operator()(int)":  "draw(int (*)(int), bool)::$_2::operator()",
		"std::vector<void (*)(int)>::at(unsigned long)":   "std::vector<void (*)(int)>::at()",
	} {
		if got := list([]string{in}, false); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	if got := list([]string{"a", "b", "b", "c", "d", "e", "f"}, false); got != "a, b, c, d, 2 more" {
		t.Error(got)
	}
}
