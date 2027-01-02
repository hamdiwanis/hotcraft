package e2e

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Something else than hcc has changed the code of a library.
func TestAttachOtherCode(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	cmd := a.alone(a.dir)
	a.next()
	proc := fmt.Sprintf("/proc/%d/", cmd.Process.Pid)
	maps, _ := os.ReadFile(proc + "maps")
	var from, to int64
	fmt.Sscanf(regexp.MustCompile(`(?m)^\S+ r-xp .*/libengine\.so$`).FindString(string(maps)), "%x-%x", &from, &to)
	mem, err := os.OpenFile(proc+"mem", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	code := make([]byte, to-from)
	mem.ReadAt(code, from)
	padding := []byte("\x0f\x1f\x80\x00\x00\x00\x00")
	if runtime.GOARCH == "arm64" {
		padding = bytes.Repeat([]byte("\x1f\x20\x03\xd5"), 3)
	}
	if i := bytes.Index(code, padding); i < 0 {
		t.Fatal("no byte that doesn't matter")
	} else if _, err := mem.WriteAt([]byte{1}, from+int64(i+4)); err != nil {
		t.Fatal(err)
	}
	a.attach(cmd)
	const why = "the code of libengine.so isn't what its file has"
	a.waitLog(why)
	if said := a.edit("engine.cpp", "side * side", "side * side + 1"); !strings.Contains(said, "not patched") || !strings.Contains(said, why) {
		t.Errorf("a library with other code: %s", said)
	}
	a.want(a.next(), "area", "9")
}
