package e2e

import "testing"

// What a function catches is not in its code.
func TestCatch(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.patched(a.edit("other.cpp", "(const std::exception &e)", "(const std::runtime_error &e)"), "guarded(int)")
	a.patched(a.edit("other.cpp", "(const std::runtime_error &e)", "(const std::exception &e)"), "guarded(int)")
	a.want(a.next(), "guarded", "2/-31")
}
