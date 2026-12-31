package link

import (
	"bytes"
	"errors"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/entry"
)

func TestMark(t *testing.T) {
	for _, c := range []struct {
		arch string
		jump uint64
	}{{"amd64", 5}, {"arm64", 4}} {
		p := &Program{JumpSize: c.jump, CodeEnd: 0x20000, DataEnd: 0x30000}
		patch := &Patch{CodeAddr: 0x10000, DataAddr: 0x20000, Code: make([]byte, 7), Data: make([]byte, 70), Redirects: []Redirect{{To: 0x10000}, {To: 0x10004}, {To: 0x8000}}}
		if err := p.Mark(patch); err != nil {
			t.Fatal(err)
		}
		if r := patch.Redirects[2]; r.To != 0x8000 || r.Mark != 0 {
			t.Errorf("%s: the way to older code is %+v", c.arch, r)
		}
		for i, r := range patch.Redirects[:2] {
			want, _ := entry.Marked(c.arch, []uint64{0x10000, 0x10004}[i], r.To, 0x20080+uint64(i))
			if at := r.To - patch.CodeAddr; r.Mark != 0x20080+uint64(i) || at < 7 || !bytes.HasPrefix(patch.Code[at:], want) {
				t.Errorf("%s: function %d has its mark at %#x, and % x", c.arch, i, r.Mark, patch.Code)
			}
		}
		if len(patch.Code)%MarkSize != 0 || len(patch.Data) != 0xc0 {
			t.Errorf("%s: %d bytes of code and %d of data", c.arch, len(patch.Code), len(patch.Data))
		}
		none := &Patch{Redirects: []Redirect{{To: 0x8000}}}
		if err := p.Mark(none); err != nil || len(none.Code)+len(none.Data) > 0 {
			t.Errorf("%s: a patch without code: %v, %+v", c.arch, err, none)
		}
		p.DataEnd = 0x20040
		patch.Redirects[0].To = 0x10000
		if err := p.Mark(patch); !errors.As(err, new(*Restart)) {
			t.Errorf("%s: no room, but %v", c.arch, err)
		}
	}
}
