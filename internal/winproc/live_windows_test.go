package winproc

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// app is a running program that was built in the usual way, and its sources.
type app struct {
	*testing.T
	dir      string
	compiler string
	flags    []string
	*Process
	prog  *link.Program
	add   uint64 // RtlAddFunctionTable
	texts map[string]string
	n     int

	mu   sync.Mutex
	last map[string]string
	all  []string
}

func start(t *testing.T, compiler string, flags ...string) *app {
	if _, err := exec.LookPath(compiler); err != nil {
		t.Skip(err)
	}
	a := &app{T: t, dir: t.TempDir(), compiler: compiler, flags: append([]string{"/nologo", "/EHsc"}, flags...), texts: map[string]string{}}
	for _, f := range []string{"app.cpp", "other.cpp"} {
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		a.texts[f] = strings.ReplaceAll(string(b), "\r\n", "\n")
		a.save(f)
	}
	link := []string{"/link", "/DEBUG"}
	if i := slices.Index(a.flags, "/link"); i >= 0 {
		a.flags, link = slices.Clone(a.flags[:i]), append(link, a.flags[i+1:]...)
	}
	a.tool(compiler, slices.Concat(a.flags, []string{"/Zi", "/Feapp.exe", "app.cpp", "other.cpp"}, link)...)
	cmd := exec.Command(filepath.Join(a.dir, "app.exe"))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		for s := bufio.NewScanner(out); s.Scan(); {
			a.mu.Lock()
			a.all = append(a.all, s.Text())
			if strings.HasPrefix(s.Text(), "n=") {
				a.last = map[string]string{}
				for _, f := range strings.Fields(s.Text()) {
					k, v, _ := strings.Cut(f, "=")
					a.last[k] = v
				}
			}
			a.mu.Unlock()
		}
		t.Log("the program ended: ", cmd.Wait())
		close(ended)
	}()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-ended
		if t.Failed() {
			t.Logf("its last lines:\n%s", strings.Join(a.all[max(0, len(a.all)-5):], "\n"))
		}
	})
	a.expect("looped=1")
	began := time.Now()
	if a.Process, err = Open(uint32(cmd.Process.Pid)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Process.Close() })
	a.read(filepath.Join(a.dir, "app.exe"))
	t.Logf("attached in %v, with both compiles", time.Since(began).Round(time.Millisecond))
	return a
}

// read tells the linker what the program has.
func (a *app) read(exe string) {
	a.Helper()
	im, err := image.Open(exe)
	a.must(err)
	libs, err := a.Libraries()
	a.must(err)
	a.add, err = libs.Find("RtlAddFunctionTable")
	a.must(err)
	base, size := libs[0].Base, libs[0].Size
	const room = 16 << 20
	at, err := a.Room(base+size, base+1<<31, room, room)
	a.must(err)
	slide := base - im.Base()
	a.prog = &link.Program{Globals: known(im.Globals, slide), Locals: map[string]map[string]*link.Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{},
		Unsure: map[string]*link.Unsure{}, Optimised: map[string]bool{}, Fresh: map[string]bool{}, Foreign: map[string]string{}, Rebuilt: map[string]*link.Rebuilt{},
		Blocks: new(uint64), JumpSize: jumpSize, Page: 4096, Windows: true,
		Code: at, CodeEnd: at + room, DataAt: at + room, DataEnd: at + 2*room}
	a.prog.Header, a.prog.Lookup = base, libs.Find
	a.prog.Read = func(at, n uint64) []byte { return im.Code(at-slide, n) }
	for f := range a.texts {
		units, _ := im.Find(filepath.Join(a.dir, f))
		if len(units) != 1 {
			a.Fatalf("the program has %d files that may be %s", len(units), f)
		}
		a.prog.Locals[f] = known(im.Locals(units[0]), slide)
		a.prog.Baseline(f, a.compile(f))
	}
}

func known(syms map[string]image.Sym, slide uint64) map[string]*link.Known {
	out := map[string]*link.Known{}
	for n, y := range syms {
		out[n] = &link.Known{Addr: y.Addr, Size: y.Size, TLS: y.TLS, Also: y.Also}
		if !y.TLS {
			out[n].Addr += slide
		}
	}
	return out
}

func (a *app) tool(name string, args ...string) {
	a.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = a.dir
	if b, err := cmd.CombinedOutput(); err != nil {
		a.Fatalf("%s %s: %v\n%s", name, args, err, b)
	}
}

func (a *app) save(file string) {
	if err := os.WriteFile(filepath.Join(a.dir, file), []byte(a.texts[file]), 0o600); err != nil {
		a.Fatal(err)
	}
}

// compile makes an object file as hcc would: with each function on its own, and without the program's PDB.
func (a *app) compile(file string) *obj.File {
	a.Helper()
	a.n++
	out := fmt.Sprintf("%s.%d.obj", file, a.n)
	a.tool(a.compiler, slices.Concat(a.flags, []string{"/Z7", "/Gy", "/Gw", "/c", file, "/Fo" + out})...)
	out = filepath.Join(a.dir, out)
	o, err := obj.Open(out)
	a.must(err)
	_, o.Lambdas, err = layout.Read(out, os.ReadFile)
	a.must(err)
	return o
}

// edit changes a source, as pairs of old and new text, and patches the program.
func (a *app) edit(file string, pairs ...string) error {
	a.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(a.texts[file], pairs[i]) != 1 {
			a.Fatalf("%q isn't there once", pairs[i])
		}
		a.texts[file] = strings.Replace(a.texts[file], pairs[i], pairs[i+1], 1)
	}
	a.save(file)
	t := time.Now()
	is := a.compile(file)
	compiled := time.Since(t)
	names, stood, err := a.patch(file, is)
	if err != nil {
		return err
	}
	a.Logf("%s · compile %v, the rest %v, stood still %v", strings.Join(names, ", "), compiled.Round(time.Millisecond), (time.Since(t) - compiled).Round(10*time.Microsecond), stood.Round(time.Microsecond))
	return nil
}

// patch gives the program what a new object file has. It returns the changed functions, and how long
// the program stood still.
func (a *app) patch(file string, is *obj.File) ([]string, time.Duration, error) {
	changes := []link.Change{{Source: file, New: is}}
	if why := link.Match([]link.Part{{Program: a.prog, Changes: changes}}); why != nil {
		return nil, 0, errors.New(strings.Join(why, "; "))
	}
	patch, err := a.prog.Link(changes)
	if err != nil {
		return nil, 0, err
	}
	if len(patch.Kept) > 0 {
		return nil, 0, fmt.Errorf("a new initial value: %s", patch.Kept)
	}
	for _, w := range append([]link.Write{{Addr: patch.CodeAddr, Data: patch.Code}, {Addr: patch.DataAddr, Data: patch.Data}}, patch.Writes...) {
		if err := a.Write(w.Addr, w.Data); err != nil {
			return nil, 0, err
		}
	}
	patch.Spend()
	if err := a.Allow(patch.Taken); err != nil {
		return nil, 0, err
	}
	if patch.Unwind != 0 {
		from := patch.Unwind - patch.DataAddr
		t := Table{Base: a.prog.Header, From: patch.CodeAddr, To: patch.CodeAddr + uint64(len(patch.Code)), Entries: patch.Data[from : from+patch.UnwindLen]}
		if err := a.Learn(a.add, t, patch.Unwind); err != nil {
			return nil, 0, err
		}
	}
	for _, f := range patch.Inits {
		if _, err := a.Call(false, 5*time.Second, f); err != nil {
			return nil, 0, err
		}
	}
	var jumps []Jump
	for _, r := range patch.Redirects {
		jumps = append(jumps, Jump{r.At, r.To})
	}
	stood, err := a.Redirect(time.Second, jumps)
	if err != nil {
		return nil, 0, err
	}
	patch.Commit()
	return patch.Names(), stood, nil
}

func (a *app) must(err error) {
	a.Helper()
	if err != nil {
		a.Fatal(err)
	}
}

func (a *app) value(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, _ := strconv.Atoi(a.last[name])
	return n
}

// expect waits for a line with all of these.
func (a *app) expect(want ...string) {
	a.Helper()
	a.mu.Lock()
	from := len(a.all)
	a.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		a.mu.Lock()
		for _, line := range a.all[from:] {
			ok := true
			for _, w := range want {
				ok = ok && regexp.MustCompile(`(^| )`+w+`( |$)`).MatchString(line)
			}
			if ok {
				a.mu.Unlock()
				return
			}
		}
		a.mu.Unlock()
	}
	a.Fatalf("no line with %q", want)
}

func TestEdits(t *testing.T) {
	for _, c := range []string{"cl", "clang-cl"} {
		for _, flags := range [][]string{{"/Od", "/MDd"}, {"/Od", "/MTd"}, {"/Od", "/MDd", "/JMC", "/RTC1", "/GS", "/sdl", "/guard:cf"}} {
			t.Run(strings.ReplaceAll(c+" "+strings.Join(flags, " "), "/", ""), func(t *testing.T) {
				t.Parallel()
				edits(start(t, c, flags...))
			})
		}
	}
}

func edits(a *app) {
	a.expect("area=20", "text=before", "caught=(-3|[0-9]*[02468])")

	// statics, also those with the same name in another file, and the one with a constructor
	steps, calls := a.value("step"), a.value("calls")
	a.must(a.edit("app.cpp", "helper(steps) * 1", "helper(steps) + 1000000"))
	a.expect("step=100[0-9]*")
	if s, c := a.value("step")-1000000, a.value("calls"); s < steps || s > steps+500 || c < calls {
		a.Fatalf("step went from %d to %d, calls from %d to %d", steps, s, calls, c)
	}
	a.must(a.edit("app.cpp", "return x + 1;", "return x + 2000000;"))
	a.expect("step=300[0-9]*", "twice=0")
	other := a.value("other")
	a.must(a.edit("other.cpp", "return x * 2;", "return x * 2 + 7;"))
	a.expect("twice=7")
	if n := a.value("other"); n < other {
		a.Fatalf("other went from %d to %d", other, n)
	}

	// a text, a virtual function, a thread-local variable
	a.must(a.edit("app.cpp", `"before"`, `"after"`, "return 20;", "return 21;", "mine += 1", "mine += 1000"))
	a.expect("text=after", "area=21", "mine=[0-9]{4,}")

	// new functions, a new global, what the program never called before
	err := a.edit("app.cpp", "static const char *text() {", "#include <cmath>\nint fresh = 5;\nstatic int brand_new(int x) { return x + ++fresh; }\nstatic int by_pointer(int x) { int (*volatile p)(int) = brand_new; return p(x); }\nstatic const char *text() {\n\tstatic char b[99];\n\tsprintf_s(b, \"%d/%d/%.0f\", by_pointer(1) > 6, GetTickCount64() > 0, std::hypot(3.0, 4.0 + n_()));\n\treturn b;", "static int helper", "static double n_() { return 0; }\nstatic int helper")
	if slices.Contains(a.flags, "/MTd") { // the C library is in the program, but only what it uses of it
		if err == nil || !strings.Contains(err.Error(), "has no hypot") {
			a.Fatal(err)
		}
		err = a.edit("app.cpp", "std::hypot(3.0, 4.0 + n_())", "5.0 + n_()")
	}
	a.must(err)
	a.expect("text=1/1/5")
	a.must(a.edit("app.cpp", "x + ++fresh", "fresh"))
	a.expect("text=1/1/5")

	// exceptions: through a patched function, caught by one, thrown by one, and of a new type
	a.must(a.edit("app.cpp", "return n;\n}\n\nstatic int caught", "return n + 1000000;\n}\n\nstatic int caught"))
	a.expect("caught=100[0-9]*")
	a.expect("caught=-3")
	a.must(a.edit("app.cpp", "return -(int)", "return -40 - (int)"))
	a.expect("caught=-43")
	a.must(a.edit("app.cpp", `throw Broken("odd")`, `throw Broken("strange")`))
	a.expect("caught=-47")
	a.must(a.edit("app.cpp", "static int thrown", "struct Newer : std::logic_error { using logic_error::logic_error; };\nstatic int thrown", `throw Broken("strange")`, `throw Newer("new type")`))
	a.expect("caught=-48")
	a.must(a.edit("app.cpp", "} catch (const std::exception &e) {", "} catch (const Newer &) {\n\t\treturn -99;\n\t} catch (const std::exception &e) {"))
	a.expect("caught=-99")
	a.must(a.edit("app.cpp", "return -99;", "return -98;"))
	a.expect("caught=-98")
	a.must(a.edit("app.cpp", "catch (const Newer &)", "catch (const std::bad_alloc &)"))
	a.expect("caught=-48")

	// what would need more than new code
	if err := a.edit("app.cpp", "int fresh = 5", "int fresh = 6"); err == nil || !strings.Contains(err.Error(), "initial value") {
		a.Error(err)
	}
	a.expect("wrong=0", "looped=1")
	a.mu.Lock()
	defer a.mu.Unlock()
	if n := strings.Count(strings.Join(a.all, "\n"), "made log"); n != 1 {
		a.Errorf("the static with a constructor was made %d times", n)
	}
}

// TestMore makes edits whose names, types or unwind information need more than the ones in TestEdits.
func TestMore(t *testing.T) {
	for _, c := range []string{"cl", "clang-cl"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			more(start(t, c, "/Od", "/MDd"))
		})
	}
}

func more(a *app) {
	// an exception that is caught and thrown again in new code
	a.must(a.edit("app.cpp", "static int caught(int n) {\n\ttry {\n\t\treturn thrown(n);", "static int again(int n) {\n\ttry {\n\t\treturn thrown(n);\n\t} catch (const std::runtime_error &) {\n\t\tthrow;\n\t}\n}\n\nstatic int caught(int n) {\n\ttry {\n\t\treturn again(n) + 1000000;"))
	a.expect("caught=-3")
	a.expect("caught=100[0-9]*")

	// lambdas, and blocks that come before a static
	a.expect("lambda=11")
	a.must(a.edit("app.cpp", "return x + n;", "return x + n + 100;"))
	a.expect("lambda=111")
	a.must(a.edit("app.cpp", "auto f = [n](int x)", "auto h = [](int x) { return x * 1000; };\n\tauto f = [n](int x)", "return g(1) - n;", "return g(1) - n + h(2);"))
	a.expect("lambda=2111")
	text := a.texts["app.cpp"]
	if err := a.edit("app.cpp", "auto f = [n](int x)", "auto f = [n, h](int x)"); err == nil || !strings.Contains(err.Error(), "captures") {
		a.Error(err)
	}
	a.texts["app.cpp"] = text
	steps := a.value("step")
	a.must(a.edit("app.cpp", "\tstatic int steps;", "\tif (n == -5) {\n\t\tstatic int never = 7;\n\t\tnever++;\n\t}\n\tstatic int steps;"))
	a.expect("step=[0-9]+")
	if s := a.value("step"); s < steps || s > steps+500 {
		a.Fatalf("step went from %d to %d", steps, s)
	}

	// a static that is set up when the new code first runs, and a new class
	a.must(a.edit("app.cpp", "static const char *text() {", "struct Round : Shape {\n\tint area() override { return 3; }\n};\nstatic const char *text() {\n\tstatic std::string made = std::string(\"made\") + \" here\";\n\tstatic Shape *shapes[] = {new Round, new Square};\n\tif (dynamic_cast<Round *>(shapes[0]) && !dynamic_cast<Round *>(shapes[1]) && made.size() == 9 && shapes[0]->area() == 3) return \"all-right\";"))
	a.expect("text=all-right")
}

// The linker can make one function of two that are the same. A change to one would change the other.
func TestFolded(t *testing.T) {
	for _, c := range []string{"cl", "clang-cl"} {
		t.Run(c, func(t *testing.T) {
			a := start(t, c, "/Od", "/MDd", "/Gy", "/link", "/OPT:ICF", "/INCREMENTAL:NO")
			for _, edit := range [][3]string{{"other.cpp", "int single(int x) { return x - 9; }", "int single(int x) { return x - 8; }"}, {"other.cpp", "static int hidden(int x) { return x - 7; }", "static int hidden(int x) { return x - 6; }"}} {
				err := a.edit(edit[0], edit[1], edit[2])
				if err == nil || !strings.Contains(err.Error(), "have the same code in the program") {
					t.Error(err)
				}
				a.texts[edit[0]] = strings.Replace(a.texts[edit[0]], edit[2], edit[1], 1)
			}
			a.must(a.edit("other.cpp", "return x * 2;", "return x * 2 + 7;"))
			a.expect("twice=7")
		})
	}
}

// Three threads call a function all the time while it is replaced again and again.
func TestStorm(t *testing.T) {
	for _, c := range []string{"cl", "clang-cl"} {
		t.Run(c, func(t *testing.T) {
			a := start(t, c, "/Od", "/MDd")
			one := a.compile("app.cpp")
			a.texts["app.cpp"] = strings.Replace(a.texts["app.cpp"], "n * 2 - n * 2 + 1", "n * 3 - n * 3 + 2", 1)
			a.save("app.cpp")
			two := a.compile("app.cpp")
			var most, all time.Duration
			const times = 500
			for i := range times {
				names, stood, err := a.patch("app.cpp", two)
				if err != nil || len(names) != 1 {
					t.Fatal(i, names, err)
				}
				one, two = two, one
				most, all = max(most, stood), all+stood
			}
			t.Logf("%d patches, the program stood still for %v each, %v at most", times, all/times, most)
			a.expect("wrong=0", "looped=1")
		})
	}
}
