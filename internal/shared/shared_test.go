package shared

import (
	"testing"
	"unsafe"
)

func same(a, b string) bool { return a == b && unsafe.StringData(a) == unsafe.StringData(b) }

func TestKeys(t *testing.T) {
	long := []byte("before name after")
	get := func(m map[string]string) (k, v string) {
		for k, v = range Keys(m) {
		}
		return k, v
	}
	k1, v1 := get(map[string]string{string(long[7:11]): string(long[12:])})
	k2, v2 := get(map[string]string{string(long[7:11]): string(long[12:])})
	if k1 != "name" || v1 != "after" || !same(k1, k2) || !same(v1, v2) {
		t.Errorf("%q: %q and %q: %q aren't the same strings", k1, v1, k2, v2)
	}
	if n := Keys(map[string]int{"name": 3}); len(n) != 1 || n["name"] != 3 {
		t.Error(n)
	}
	if Keys[int](nil) != nil {
		t.Error("no map became one")
	}
}
