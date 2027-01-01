package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const releaseScript = "../../packaging/release.sh"

func TestRelease(t *testing.T) {
	out := filepath.Join(t.TempDir(), "a folder")
	if said, err := exec.Command(releaseScript, "1.2.3", out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	formula, sums := read("hotcraft.rb"), read("SHA256SUMS")
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-arm64"} {
		name := "hcc-" + platform + ".tar.gz"
		archive := read(name)
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(archive)))
		if !strings.Contains(sums, sum+"  "+name+"\n") {
			t.Errorf("SHA256SUMS lacks %s  %s:\n%s", sum, name, sums)
		}
		if _, after, _ := strings.Cut(formula, "/v1.2.3/"+name+"\""); !strings.HasPrefix(strings.TrimSpace(after), `sha256 "`+sum+`"`) {
			t.Errorf("the formula has another checksum than %s for %s:\n%s", sum, name, formula)
		}
		files := unpack(t, archive)
		if len(files) != 3 || files["LICENSE"] == nil || files["README.md"] == nil {
			t.Errorf("%s has %d files", name, len(files))
		}
		if platform == "darwin-arm64" {
			f, err := macho.NewFile(bytes.NewReader(files["hcc"]))
			if err != nil || f.Cpu != macho.CpuArm64 {
				t.Errorf("%s: %v", name, err)
			}
		}
		if platform == "linux-arm64" {
			f, err := elf.NewFile(bytes.NewReader(files["hcc"]))
			if err != nil || f.Machine != elf.EM_AARCH64 {
				t.Errorf("%s: %v", name, err)
			}
		}
		if platform == runtime.GOOS+"-"+runtime.GOARCH {
			bin := filepath.Join(t.TempDir(), "hcc")
			if err := os.WriteFile(bin, files["hcc"], 0o755); err != nil {
				t.Fatal(err)
			}
			if said, err := exec.Command(bin, "version").Output(); err != nil || string(said) != "hcc 1.2.3\n" {
				t.Errorf("%q, %v", said, err)
			}
		}
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		if said, err := exec.Command(ruby, "-c", filepath.Join(out, "hotcraft.rb")).CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, said)
		}
	}
	if err := exec.Command(releaseScript, "1.2.4", out).Run(); err == nil {
		t.Error("it wrote into a folder with another release")
	}
}

func unpack(t *testing.T, archive string) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if err == io.EOF {
			return files
		} else if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Mode&0o022 != 0 || (h.Name == "hcc") != (h.Mode&0o111 == 0o111) {
			t.Errorf("%s: owner %d:%d, mode %o", h.Name, h.Uid, h.Gid, h.Mode)
		}
		if files[h.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReleaseVersion(t *testing.T) {
	for _, v := range []string{"", "v1.0.0", "1.0", "1.0.0;id", "1.0.0\n2", "$(id)", "1.0.0-rc.1"} {
		out := filepath.Join(t.TempDir(), "dist")
		if said, err := exec.Command(releaseScript, v, out).CombinedOutput(); err == nil || !strings.Contains(string(said), "usage") {
			t.Errorf("%q: %v\n%s", v, err, said)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%q made a folder", v)
		}
	}
}
