package session

import (
	"bytes"
	"crypto/sha256"
	"sync"
	"weak"

	"github.com/hamdiwanis/hotcraft/internal/decl"
)

// readTexts has what was read of each text, as long as something uses it.
type readTexts struct {
	mu   sync.Mutex
	read map[[sha256.Size]byte]weak.Pointer[decl.File]
}

func (d *readTexts) get(text []byte) *decl.File {
	sum := sha256.Sum256(text)
	d.mu.Lock()
	f := d.read[sum].Value()
	d.mu.Unlock()
	if f != nil {
		return f
	}
	f = decl.Read(text)
	d.mu.Lock()
	defer d.mu.Unlock()
	if other := d.read[sum].Value(); other != nil {
		return other
	}
	if d.read == nil {
		d.read = map[[sha256.Size]byte]weak.Pointer[decl.File]{}
	}
	d.read[sum] = weak.Make(f)
	return f
}

// declared reads what a source and the project's headers declare.
func (s *Session) declared(u *unit, files []string) *decl.View {
	var out []*decl.File
	for _, name := range files {
		if text, err := u.text(name); err == nil && bytes.IndexByte(text, 0) < 0 {
			out = append(out, s.texts.get(text))
		}
	}
	return decl.NewView(out)
}
