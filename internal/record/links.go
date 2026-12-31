package record

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/hamdiwanis/hotcraft/internal/private"
)

// It outlives the recording: CMake remembers where it found the compiler.
const linkFolder = "hotcraft-compilers"

func (r *Recorder) links(env []string) ([]string, error) {
	hcc, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(r.Path), linkFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := os.Getenv("PATH")
	names := map[string]bool{}
	for _, p := range filepath.SplitList(path) {
		files, _ := os.ReadDir(p)
		for _, f := range files {
			if n := f.Name(); known(n) || slices.Contains(r.own, n) {
				names[n] = true
			}
		}
	}
	old, err := os.ReadDir(dir)
	for _, f := range old {
		if !f.IsDir() && !names[f.Name()] {
			err = errors.Join(err, os.Remove(filepath.Join(dir, f.Name())))
		}
	}
	for n := range names {
		err = errors.Join(err, link(hcc, filepath.Join(dir, n)))
	}
	for _, v := range []string{"CC", "CXX"} {
		if cc, options, _ := strings.Cut(os.Getenv(v), " "); filepath.IsAbs(cc) && exists(cc) {
			err = errors.Join(err, link(hcc, dir+cc))
			env = append(env, v+"="+strings.TrimSpace(dir+cc+" "+options))
		}
	}
	return append(env, "PATH="+dir+string(filepath.ListSeparator)+path), err
}

func link(to, path string) error {
	if old, err := os.Readlink(path); err == nil && old == to {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.Symlink(to, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func startedAs(path string) (dir, name string) {
	if !strings.Contains(path, "/") {
		path, _ = exec.LookPath(path)
	}
	for range 10 { // a build can have links to the link
		if dir, name, ok := strings.Cut(path, "/"+linkFolder+"/"); ok {
			return dir + "/" + linkFolder, name
		}
		to, err := os.Readlink(path)
		if err != nil {
			break
		}
		path = abs(filepath.Dir(path), to)
	}
	return "", ""
}

// Compile becomes the compiler if hcc was started through a link.
func Compile() {
	dir, name := startedAs(os.Args[0])
	if name == "" {
		return
	}
	self, _ := os.Executable()
	compiler := ""
	if strings.Contains(name, "/") {
		compiler = "/" + name
	}
	var path []string
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if real(p) == real(dir) {
			continue
		}
		path = append(path, p)
		file := filepath.Join(p, name)
		if fi, err := os.Stat(file); compiler == "" && err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 && real(file) != real(self) {
			compiler = file
		}
	}
	if compiler == "" {
		fmt.Fprintf(os.Stderr, "%s: not found\n", name)
		os.Exit(127)
	}
	args := append([]string{compiler}, os.Args[1:]...)
	env := slices.DeleteFunc(relevant(os.Environ()), func(v string) bool { return strings.HasPrefix(v, inPath) })
	env = append(env, inPath+strings.Join(path, string(filepath.ListSeparator)))
	if f, err := os.OpenFile(os.Getenv(logVar), os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0); err == nil {
		if cwd, err := os.Getwd(); err == nil && ours(f) {
			f.Write((&command{path: compiler, dir: cwd, args: args, env: env}).encode())
		}
		f.Close()
	}
	os.Unsetenv(logVar)
	os.Setenv("PATH", strings.Join(path, string(filepath.ListSeparator)))
	err := syscall.Exec(compiler, args, os.Environ())
	if errors.Is(err, syscall.ENOEXEC) {
		err = syscall.Exec("/bin/sh", append([]string{"sh"}, args...), os.Environ()) // a script without #!
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", compiler, err)
	os.Exit(126)
}

// ours is false if somebody else has taken the path since hcc ended.
func ours(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode().IsRegular() && private.Owner(fi) == os.Geteuid() && fi.Sys().(*syscall.Stat_t).Nlink == 1
}
