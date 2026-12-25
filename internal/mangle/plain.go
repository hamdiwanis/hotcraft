package mangle

import (
	"regexp"
	"strconv"
	"strings"
)

const nameless = "12_GLOBAL__N_1"

var inner = regexp.MustCompile(`\d_Z`)

// Plain returns a symbol without the L that gcc 15 puts before a function or
// variable of a namespace without a name. Other compilers only write it if that
// is static too.
func Plain(symbol string) string {
	from := 0
	for {
		at := strings.Index(symbol[from:], nameless)
		if at < 0 {
			return symbol
		}
		// A symbol inside of another one comes after its length.
		if m := inner.FindStringIndex(symbol); m != nil && m[0] < from+at {
			return symbol
		}
		for from += at + len(nameless); from < len(symbol); {
			rest := symbol[from:]
			if len(rest) > 1 && rest[0] == 'L' && digit(rest[1]) {
				symbol = symbol[:from] + rest[1:]
				break
			}
			n := 0
			for n < len(rest) && digit(rest[n]) {
				n++
			}
			size, err := strconv.Atoi(rest[:n])
			if err != nil || n+size > len(rest) {
				break
			}
			from += n + size
		}
	}
}
