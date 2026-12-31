package agent

import (
	"net"
	"path/filepath"
	"testing"
)

// The program can end right after its last answer.
func TestEnd(t *testing.T) {
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := range 200 {
		c, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		there, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer there.Close() // what the program started keeps it open
		there.Write([]byte{done, 0, 0, 0, 2, 0, 0, 0, 'o', 'k'})
		a := listen(c, false)
		go a.End()
		if b, err := a.reply(); err != nil || string(b) != "ok" {
			t.Fatalf("%d: got %q, %v", i, b, err)
		}
		if _, err := a.reply(); err == nil {
			t.Fatal("it is still open")
		}
	}
}
