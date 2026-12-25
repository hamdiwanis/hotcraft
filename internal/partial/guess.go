package partial

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
)

var include = regexp.MustCompile(`(?m)^\s*#\s*include\s*["<]([^">]+)[">]`)

// guess returns the sources that look most like the symbols the linker misses.
func (t *test) guess(p *plan, said string) []*object {
	plain := demangle(said)
	names := strings.Split(demangle(strings.Join(p.open, "\n")), "\n")
	texts := map[*object]string{}
	var mu sync.Mutex
	each(t.all, func(o *object) {
		b, _ := os.ReadFile(o.source)
		mu.Lock()
		texts[o] = string(b)
		mu.Unlock()
	})
	headers := map[string]bool{}
	for o := range p.in {
		for _, m := range include.FindAllStringSubmatch(texts[o], -1) {
			headers[stem(m[1])] = true
		}
	}
	var out []*object
	for i, n := range p.open {
		if !strings.Contains(said, n) && (len(names) != len(p.open) || !strings.Contains(plain, names[i])) {
			continue
		}
		words := identifiers(n)
		var best *object
		most := -1
		for _, o := range t.all {
			if o.fresh || o.source == "" {
				continue
			}
			score := 0
			for _, w := range words {
				if strings.Contains(texts[o], w) {
					score += 2
				}
			}
			if o.syms != nil && score < 2*len(words) {
				continue
			}
			if headers[stem(o.source)] {
				score++
			}
			if score > most {
				best, most = o, score
			}
		}
		if best != nil && !slices.Contains(out, best) {
			out = append(out, best)
		}
	}
	return out
}

func stem(path string) string {
	b := filepath.Base(path)
	return strings.TrimSuffix(b, filepath.Ext(b))
}

// identifiers returns Foo and bar for _ZN3Foo3barEi.
func identifiers(symbol string) []string {
	s := symbol
	if strings.HasPrefix(s, "__Z") || runtime.GOOS == "darwin" && strings.HasPrefix(s, "_") {
		s = s[1:]
	}
	s, ok := strings.CutPrefix(s, "_Z")
	if !ok {
		return []string{s}
	}
	nested := false
	var out []string
	for len(s) > 0 {
		n := 0
		for len(s) > 0 && s[0] >= '0' && s[0] <= '9' {
			n = n*10 + int(s[0]-'0')
			s = s[1:]
		}
		switch {
		case n > 0 && n <= len(s):
			out = append(out, s[:n])
			if s = s[n:]; !nested {
				return out
			}
		case len(out) > 0:
			return out
		case s[0] == 'N':
			nested = true
			s = s[1:]
		default:
			s = s[1:]
		}
	}
	return out
}

func each(all []*object, f func(*object)) {
	next := make(chan *object)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for o := range next {
				f(o)
			}
		}()
	}
	for _, o := range all {
		next <- o
	}
	close(next)
	wg.Wait()
}
