package move

import (
	"debug/elf"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const runner = `
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <sys/mman.h>
#include "text.h"
extern "C" {
int ran, flag, one, two;
long *kept;
static char **todo;
__asm__(".text\n.balign 4096\n.globl room\nroom: .skip 4096\n");
static void patch() {
	for (; *todo && **todo != '-'; todo++) {
		char *s;
		unsigned char *p = (unsigned char *)strtoul(*todo, &s, 16), *from = p;
		mprotect((void *)((unsigned long)p & -65536ul), 2 << 16, PROT_READ | PROT_WRITE | PROT_EXEC);
		for (s++; *s; s += 2) {
			char b[3] = {s[0], s[1], 0};
			*p++ = strtoul(b, 0, 16);
		}
		__builtin___clear_cache((char *)from, (char *)p);
	}
	if (*todo) todo++;
}
int rest(long n) {
	ran++;
	printf("%ld ", n);
	*kept += 100;
	if (ran == 3 || ran == 7) patch();
	return ran < 12;
}
void keep(long *p) { kept = p; }
long wide(int *p, int n) { long all = 0; for (int i = 0; i < n; i++) all += p[i] += i; return all; }
long ten(long a, long b, long c, long d, long e, long f, long g, long h, long i, double j, long *k) { return *k += a + b * c + d * e + f * g + h * i + (long)j; }
void fails(long n) { if (ran % 4 == 1) throw n; }
void leaves(long) { if (ran == 10) throw 'x'; }
}
static int alive;
Text::Text(long n) : self(this), size(n) { alive++; }
Text::Text(const Text &t) : self(this), size(t.size + 1) { alive++; }
Text::~Text() { if (self != this) puts("another object"); alive--; }
long Text::length() const { return self == this ? size : -1000000; }
volatile long longs[10] = {3, 5, 7, 11, 13, 17, 19, 23, 29, 31};
volatile double doubles[8] = {.5, .25, .125, 2, 4, 8, 16, 32};
static __attribute__((noinline)) void outer() {
	long a = longs[0], b = longs[1], c = longs[2], d = longs[3], e = longs[4], f = longs[5], g = longs[6], h = longs[7], i = longs[8], j = longs[9], got;
	double k = doubles[0], l = doubles[1], m = doubles[2], n = doubles[3], o = doubles[4], p = doubles[5], q = doubles[6], r = doubles[7];
	try { got = run(5, 1.5); } catch (char c) { got = c; }
	printf("%ld alive %d has %ld %ld %ld %ld %ld %ld %ld %ld %ld %ld %g %g %g %g %g %g %g %g\n", got, alive, a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p, q, r);
}
int main(int, char **argv) {
	one = atoi(argv[1]), two = atoi(argv[2]);
	todo = argv + 3;
	outer();
}
`

const text = `
struct Text { const Text *self; long size, more[4]; Text(long); Text(const Text &); ~Text(); long length() const; };
extern "C" {
extern int ran, one, two;
int rest(long); void keep(long *); long wide(int *, int); void fails(long); void leaves(long);
long ten(long, long, long, long, long, long, long, long, long, double, long *);
long run(long, double);
}
`

const body = `
#include "text.h"
extern "C" long run(long seed, double ratio) {
	long total = seed;
	double sum = ratio;
	int many[4] = {1, 2, 3, 4};
	Text first(3);
	keep(&total);
	while (rest(total)) {
		sum += 0.5;
		// here
		total += many[total & 3];
	}
	return total + (long)(sum * 2) + first.length();
}
`

// The program goes on in the new code, and then in the next one, and gets the
// same as if it had been like that from the start.
func TestGoesOn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("it changes its own code")
	}
	onHost(t, testGoesOn)
}

func testGoesOn(t *testing.T, cc compiler) {
	tool := "objcopy"
	link := slices.Clone(cc.args)
	link[0] = map[bool]string{true: "clang++", false: "g++"}[strings.Contains(link[0], "clang")]
	dir := t.TempDir()
	sh := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	cc.args = append(cc.args, "-I"+filepath.Dir(cc.write("text.h", text)))
	header := cc.args[len(cc.args)-1]
	if strings.HasPrefix(link[0], "clang") {
		cc.args = append(cc.args, "-fstandalone-debug") // as hcc compiles then
	}
	main := filepath.Join(dir, "main.o")
	sh(append(slices.Clone(link), header, "-O2", "-c", "-o", main, cc.write("main.cpp", runner))...)
	with := func(s string) string { return strings.Replace(body, "// here", s, 1) }
	program := func(objs ...string) string {
		p := filepath.Join(t.TempDir(), "app")
		sh(append(append(slices.Clone(link), "-no-pie", "-g", "-o", p, main), objs...)...)
		return p
	}
	for _, c := range []struct{ name, one, two string }{
		{"values", "total += 2;", "total += 3;"},
		{"array", "int extra[40] = {7}; total += wide(extra, 40);", "int extra[40] = {7}; total += wide(extra, 40) + 1;"},
		{"second array", "int extra[3] = {7}; total += wide(extra, 3);", "int extra[3] = {7}, other[50] = {9}; total += wide(extra, 3) - wide(other, 50);"},
		{"objects", "Text t(total); total += t.length() % 10;", "Text t(total), u(t); total += u.length() % 10 + Text(u).length() % 7;"},
		{"caught", "try { Text t(total); fails(total); total += 5; } catch (long n) { total += n % 9; }", "try { Text t(total), u(1); int extra[9] = {1}; fails(wide(extra, 9)); } catch (long n) { total += n; }"},
		{"leaves", "Text t(total); total += t.length() % 10;", "Text t(total), u(2); leaves(total); total += u.length();"},
		{"arguments", "long at[3] = {total}; total += ten(1, 2, 3, 4, 5, 6, 7, total, 9, 10.5, at + 1) % 100;", "long at[7] = {total}; total += ten(1, 2, 3, 4, 5, 6, 7, total, 9, 10.5, at + 5) % 90;"},
		{"array of objects", "Text t[3] = {total, 2, 3}; total += t[total & 1].length() % 50;", "Text t[4] = {total, 2, 3, 4}; if (total & 1) continue; total += t[3].length();"},
		{"large", "int extra[3000] = {7}; total += wide(extra, 3000) % 100;", "int extra[5000] = {7}; total += wide(extra, 5000) % 100;"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cc.t = t
			var want []string
			all, _ := cc.file("-c", cc.source(with("if (ran >= two) { "+c.two+" } else if (ran >= one) { "+c.one+" }")))
			like := program(all.Path)
			for _, n := range [][2]string{{"3", "7"}, {"4", "7"}, {"3", "8"}, {"4", "8"}} { // it may finish a round in the old code
				want = append(want, sh(like, n[0], n[1]))
			}
			for _, arrange := range []bool{false, true} {
				texts := []string{with(""), with(c.one), with(c.two)}
				f, atom := cc.file("-c", cc.source(texts[0]))
				run, err := FromObject(f, atom)
				if err != nil {
					t.Fatal(err)
				}
				if arrange && !run.Loose() {
					continue
				}
				objs, was := []string{f.Path}, run
				type step struct {
					run  *Func
					plan *Plan
					code []byte
				}
				var steps []step
				for n, text := range texts[1:] {
					f, atom := cc.file("-c", cc.source(text))
					new, err := FromObject(f, atom)
					if err != nil {
						t.Fatal(err)
					}
					e, err := NewEdit(run, was, new)
					if err != nil {
						t.Fatal(err)
					}
					plan, err := e.Direct(new)
					if err != nil && !arrange {
						t.Logf("direct: %v", err)
						break
					}
					code := new.Code
					if arrange {
						f, atom = cc.looseFile(text, new)
						base, err := FromObject(f, atom)
						if err != nil {
							t.Fatal(err)
						}
						if plan, err = e.Arrange(base); err != nil {
							t.Fatal(err)
						}
						code = base.Code
					}
					o := filepath.Join(t.TempDir(), "new.o")
					sh(tool, "--redefine-sym", fmt.Sprint("run=run", n), f.Path, o)
					objs = append(objs, o)
					steps = append(steps, step{run, plan, code})
					run, was = plan.Target, new
				}
				if len(steps) < 2 {
					continue
				}
				p := program(objs...)
				args := []string{p, "0", "0"}
				at, section := addresses(t, p)
				room := at["room"]
				for n, s := range steps {
					from, to := at["run"], at[fmt.Sprint("run", n)]
					if n > 0 {
						from = at[fmt.Sprint("run", n-1)]
					}
					for i, b := range s.plan.Target.Code {
						if b != s.code[i] {
							args = append(args, fmt.Sprintf("%x:%02x", to+uint64(i), b))
						}
					}
					if addr, b := section(".eh_frame"); arrange {
						for _, fde := range frames(addr, b, to) {
							now := slices.Clone(fde.Data)
							s.plan.Target.Unwind(now)
							args = append(args, fmt.Sprintf("%x:%x", fde.at, now))
						}
					}
					for _, j := range s.plan.Jumps {
						b, err := s.plan.Trampoline(j, s.run, room, to+uint64(j.To), at["flag"])
						if err != nil {
							t.Fatal(err)
						}
						jump := from + uint64(j.At)
						w := append([]byte{0xe9}, le.AppendUint32(nil, uint32(room-jump-5))...)
						if run.arm {
							w = le.AppendUint32(nil, 0x14000000|uint32(room-jump)>>2&0x3ffffff)
						}
						args = append(args, fmt.Sprintf("%x:%x", room, b), fmt.Sprintf("%x:%x", jump, w))
						room += TrampolineSize
					}
					args = append(args, "-")
				}
				got := sh(args...)
				if !slices.Contains(want, got) {
					t.Errorf("arranged %v:\n%swant one of\n%s", arrange, got, strings.Join(want, ""))
				}
			}
		})
	}
}

func addresses(t *testing.T, p string) (map[string]uint64, func(string) (uint64, []byte)) {
	e, err := elf.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	syms, err := e.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]uint64{}
	for _, s := range syms {
		at[s.Name] = s.Value
	}
	return at, func(name string) (uint64, []byte) {
		s := e.Section(name)
		b, err := s.Data()
		if err != nil {
			t.Fatal(err)
		}
		return s.Addr, b
	}
}

type frame struct {
	obj.Record
	at uint64
}

// frames returns the record of .eh_frame for the function at an address.
func frames(addr uint64, b []byte, fn uint64) (out []frame) {
	for i := 0; i+12 <= len(b); {
		n := int(le.Uint32(b[i:])) + 4
		if start := addr + uint64(i) + 8 + uint64(int64(int32(le.Uint32(b[i+8:])))); le.Uint32(b[i+4:]) != 0 && start == fn {
			out = append(out, frame{obj.Record{Data: b[i : i+n]}, addr + uint64(i)})
		}
		i += n
	}
	return out
}
