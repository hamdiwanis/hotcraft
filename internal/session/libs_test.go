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

func TestThin(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	one := (&obj.File{Atoms: []*obj.Atom{{Data: make([]byte, 1000)}}}).Weight()
	s := &Session{units: []*unit{{}, {}}}
	for i := int64(1); i <= 5; i++ {
		for _, u := range s.units {
			f := &obj.File{Atoms: []*obj.Atom{{Data: make([]byte, 1000)}}}
			u.remember(compiled{file: f, began: at(10 * i), debug: &keptFile{b: []byte("x")}, made: map[string]version{"a.cpp": {1, at(10 * i).UnixNano()}}})
		}
	}
	s.thin(6 * one)
	for i, u := range s.units {
		if len(u.past) != 5 || u.gap != nil {
			t.Errorf("%d: %d results are left, but all fit", i, len(u.past))
		}
	}
	before := *s.units[0]
	s.thin(2 * one)
	for i, c := range before.past {
		if c.file == nil {
			t.Errorf("result %d is gone for a save that is taken back", i)
		}
	}
	for i, u := range s.units {
		if len(u.past) != 3 || u.past[0].began != at(10) || u.past[1].began != at(40) || u.past[2].began != at(50) {
			t.Errorf("%d: the wrong results are left: %d", i, len(u.past))
			continue
		}
		if c, ok := u.asOf(at(45)); !ok || c.file != u.past[1].file {
			t.Errorf("%d: a result that is still there isn't found", i)
		}
		if _, ok := u.asOf(at(35)); ok {
			t.Errorf("%d: another result stands for one that was dropped", i)
		}
		for _, c := range u.past {
			if c.debug != nil {
				t.Errorf("%d: an old result still has its whole object file", i)
			}
		}
	}
	if s.thin(0); len(s.units[0].past) != 2 || len(s.units[1].past) != 2 {
		t.Error("the results of the build and of the last save have to stay")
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

func TestSpelled(t *testing.T) {
	for name, want := range map[string]string{"g": "g", "_ZN3App4drawERKi": "draw", "_Z1gv": "g", "_ZL5levelv": "level", "_ZL5level": "level", "_ZN12_GLOBAL__N_11gEv": "g", "_ZN3AppC2Ev": "App", "_Zpl3AppS_": "", "_ZN3App99x": "App"} {
		if got := spelled(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
