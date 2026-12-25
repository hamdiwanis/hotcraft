package e2e

import "testing"

// TestAtomics uses atomic operations that the program had none of. On arm64,
// compilers call a small library for them, of which a program has only the
// parts that it uses.
func TestAtomics(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.patched(a.edit("main.cpp",
		"// EXTRA", "static std::atomic<short> few{4};\n// EXTRA",
		"int extra() { return 0; }", `int extra() {
	short is = few.exchange(4), want = 4;
	few.compare_exchange_strong(want, 5);
	few.fetch_xor(3);
	return is * 100 + few.fetch_or(8);
}`), "extra()", "*")
	a.next()
	a.want(a.next(), "extra", "1406")
}
