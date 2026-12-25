package link

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/entry"
)

const (
	MarkSize = 32 // of the code that Mark adds for a function
	markLine = 64 // of the cache, which the marks don't share with variables
)

// Mark lets a patch show which of its functions are called: each gets a byte
// in the program's memory that is 0 until then. Those that go back to the code
// of an earlier patch don't.
func (p *Program) Mark(patch *Patch) error {
	end := patch.CodeAddr + uint64(len(patch.Code))
	old := func(r Redirect) bool { return r.To < patch.CodeAddr || r.To >= end }
	if !slices.ContainsFunc(patch.Redirects, func(r Redirect) bool { return !old(r) }) {
		return nil
	}
	arch := "amd64"
	if p.JumpSize == 4 {
		arch = "arm64"
	}
	patch.Data = pad(patch.Data, markLine)
	marks := patch.DataAddr + uint64(len(patch.Data))
	patch.Data = pad(append(patch.Data, make([]byte, len(patch.Redirects))...), markLine)
	for i := range patch.Redirects {
		r := &patch.Redirects[i]
		if old(*r) {
			continue
		}
		patch.Code = padCode(patch.Code, MarkSize)
		at := patch.CodeAddr + uint64(len(patch.Code))
		b, err := entry.Marked(arch, r.To, at, marks+uint64(i))
		if err != nil {
			return err
		}
		patch.Code = padCode(append(patch.Code, b...), MarkSize)
		r.To, r.Stub, r.Mark = at, at, marks+uint64(i)
	}
	if err := p.enough(patch.CodeAddr+uint64(len(patch.Code)), patch.DataAddr+uint64(len(patch.Data))); err != nil {
		return &Restart{Reasons: []string{err.Error()}}
	}
	return nil
}
