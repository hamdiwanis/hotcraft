package session

import (
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestAsOf(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	u := &unit{}
	files := map[int64]*obj.File{}
	for s := int64(10); s <= 200; s += 10 {
		files[s] = &obj.File{}
		u.remember(compiled{file: files[s], made: map[string]version{"a.cpp": {1, at(s).UnixNano()}, "a.h": {1, at(5).UnixNano()}}})
	}
	for now, want := range map[int64]int64{10: 10, 15: 10, 140: 140, 195: 190, 200: 200, 300: 200} {
		if c, ok := u.asOf(at(now)); !ok || c.file != files[want] {
			t.Errorf("a library of %d isn't made from the source of %d", now, want)
		}
	}
	for _, now := range []int64{9, 20, 139} {
		if _, ok := u.asOf(at(now)); ok {
			t.Errorf("a library of %d, which no result is left of", now)
		}
	}
}

func TestSystem(t *testing.T) {
	for path, want := range map[string]bool{
		"": true, "/usr/lib/x86_64-linux-gnu/libc.so.6": true, "/lib64/ld-linux-x86-64.so.2": true, "/root/.cache/hotcraft/agent-1.so": true,
		"/usr/local/lib/libmine.so": false, "/home/me/game/libplugin.so": false, "/home/me/lib/agent-x.so": false,
	} {
		if system(path) != want {
			t.Errorf("%q: %v", path, !want)
		}
	}
}
