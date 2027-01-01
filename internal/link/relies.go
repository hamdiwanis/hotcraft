package link

import (
	"fmt"
	"regexp"

	"github.com/hamdiwanis/hotcraft/internal/code"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// system matches functions of the C library that throw nothing.
var system = regexp.MustCompile(`^_*(cxa_\w+|Unwind_\w+|gxx_personality_v0|stack_chk_fail|assert_fail|assert_rtn|tls_get_addr|errno_location|error|(isoc99_|isoc23_)?[sf]?scanf|v?(f|s|sn|as)?printf|` +
	`f?putc|f?puts|putchar|f(write|read|flush|open|close)|(m|c|re)alloc|free|mem(cpy|move|set|cmp|chr)|str(n?len|n?cmp|n?cpy|n?cat|r?chr|str|n?dup|toll?|toull?|to[df]|error)|` +
	`abs|abort|exit|u?sleep|nanosleep|time|clock(_gettime)?|s?rand|getenv|getpid|ato[ifl]|(sqrt|pow|sin|cos|tan|floor|ceil|fabs|fmod)f?)(_chk)?$`)

// Relies returns a function that gets other code because others in its file did, or "".
// A compiler sees what those do with exceptions, and with the stack. changed are the ones
// with other code now, and known are those that came from the compiler with them.
func Relies(was, now *obj.File, changed []string, known func(name string) bool) string {
	callers := map[string][]*obj.Atom{}
	for _, a := range was.Atoms {
		if a.Kind == obj.Text {
			names, _ := references(was, a)
			for n := range names {
				callers[n] = append(callers[n], a)
			}
		}
	}
	own := func(n string) bool { return !system.MatchString(n) }
	throws := throws(was) || throws(now)
	for _, n := range changed {
		if len(callers[n]) == 0 {
			continue
		}
		if b := was.Defs[n]; b == nil || b.Atom == nil {
			return n + " wasn't defined here before"
		}
		needs := !was.Arm64() && !was.Outside(was.Defs[n].Atom) && read(now.Defs[n].Atom).Aligned
		for _, a := range callers[n] {
			if needs && !known(a.Name()) && read(a).Loose {
				return fmt.Sprintf("%s may have to align the stack for %s", a.Name(), n)
			}
		}
		if !throws || !more(throwers(now, n, own), throwers(was, n, own)) {
			continue
		}
		seen := map[string]bool{n: true}
		for todo := []string{n}; len(todo) > 0; todo = todo[1:] {
			for _, a := range callers[todo[0]] {
				if c := a.Name(); !known(c) {
					return fmt.Sprintf("%s may have to handle exceptions of %s", c, n)
				} else if !seen[c] {
					seen[c] = true
					todo = append(todo, c)
				}
			}
		}
	}
	return ""
}

// read is careful with code that nobody can read.
func read(a *obj.Atom) code.Func {
	c, err := code.Read("amd64", a.Data, nil)
	if err != nil {
		return code.Func{Aligned: true, Loose: true}
	}
	return *c
}
