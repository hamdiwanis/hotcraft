package image

import (
	"cmp"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLook(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "a.c")
	if err := os.WriteFile(source, []byte("static int f(void) { return 0; }\nint main(void) { return f(); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := func(name string, options ...string) string {
		t.Helper()
		out := filepath.Join(dir, name)
		for _, args := range [][]string{append(options, "-c", source, "-o", out+".o"), append(options, out+".o", "-o", out)} {
			if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), args...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, b)
			}
		}
		return out
	}
	change := func(name string, at int, b []byte) string {
		t.Helper()
		text, err := os.ReadFile(filepath.Join(dir, "good"))
		if err != nil {
			t.Fatal(err)
		}
		copy(text[at:], b)
		out := filepath.Join(dir, name)
		if err := os.WriteFile(out, text, 0o755); err != nil {
			t.Fatal(err)
		}
		return out
	}
	is := func(path, want string) {
		t.Helper()
		f, err := Look(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			return
		}
		var got []string
		for name, yes := range map[string]bool{"script": f.Script == "/bin/sh", "foreign": f.Foreign != "", "static": f.Static, "setuid": f.Setuid, "stripped": f.Stripped, "bare": f.Bare} {
			if yes {
				got = append(got, name)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", filepath.Base(path), got, want)
		}
	}

	good := link("good", "-g")
	is(good, "")
	if f, _ := Look(good); len(f.Libraries) == 0 {
		t.Error("no libraries")
	}
	is(link("bare"), "bare")
	stripped := link("stripped", "-g")
	if out, err := exec.Command("strip", stripped).CombinedOutput(); err != nil {
		t.Fatalf("strip: %v\n%s", err, out)
	}
	if f, err := Look(stripped); err != nil || !f.Stripped || !f.Bare {
		t.Errorf("stripped: %+v %v", f, err)
	}
	if runtime.GOOS == "linux" {
		is(link("static", "-g", "-static"), "static")
		is(change("foreign", 18, binary.LittleEndian.AppendUint16(nil, uint16(elf.EM_RISCV))), "foreign")
	} else {
		is(change("foreign", 4, binary.LittleEndian.AppendUint32(nil, uint32(macho.CpuPpc64))), "foreign")
	}
	is(change("universal", 0, []byte{0xca, 0xfe, 0xba, 0xbe}), "foreign")
	setuid := link("setuid", "-g")
	if err := os.Chmod(setuid, 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	is(setuid, "setuid")
	is(change("script", 0, []byte("#! /bin/sh -e\n")), "script")

	for name, text := range map[string]string{"empty": "", "text": "hello world", "nothing": "#! \n"} {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte(text), 0o755)
		if f, err := Look(path); err == nil {
			t.Errorf("%s: %+v", name, f)
		}
	}
}
