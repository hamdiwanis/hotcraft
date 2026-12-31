package link

import (
	"strconv"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Lambdas are written as "head : body".
func TestStayed(t *testing.T) {
	const ones = `on ( "a" , : [ ] { n + 7 ; }; on ( "b" , : [ ] { n * 2 ; }`
	read := func(list string) (map[string]obj.Lambda, []string) {
		out, ids := map[string]obj.Lambda{}, []string{}
		for i, l := range strings.Split(list, "}; ") {
			head, body, _ := strings.Cut(l, " : ")
			ids = append(ids, strconv.Itoa(i))
			out[ids[i]] = obj.Lambda{Head: head, Body: strings.TrimSuffix(body, "}")}
		}
		return out, ids
	}
	for _, c := range []struct {
		name, was, is string
		same          bool
	}{
		{"only code that they use", ones, ones, true},
		{"one body", ones, `on ( "a" , : [ ] { n - 9 ; }; on ( "b" , : [ ] { n * 2 ; }`, true},
		{"both bodies", ones, `on ( "a" , : [ ] { x ( ) ; }; on ( "b" , : [ ] { y ( ) ; }`, true},
		{"other names, similar bodies", ones, `on ( "c" , : [ ] { n + 7 + x ; }; on ( "d" , : [ ] { n * 2 * y ; }`, true},
		{"swapped, with other bodies", ones, `on ( "b" , : [ ] { n * 20 ; }; on ( "a" , : [ ] { n + 70 ; }`, false},
		{"one gone, one new", ones, `on ( "b" , : [ ] { n * 2 + 0 * n + 1 ; }; on ( "c" , : [ ] { n - 1 ; }`, false},
		{"only the bodies swapped", ones, `on ( "a" , : [ ] { n * 2 ; }; on ( "b" , : [ ] { n + 7 ; }`, false},
		{"the same names, similar bodies", `f ( : [ ] { n + 7 ; }; f ( : [ ] { n * 2 ; }`, `f ( : [ ] { n + 9 ; }; f ( : [ ] { n * 4 ; }`, true},
		{"the same names, one gone", `f ( : [ ] { n + 7 ; }; f ( : [ ] { n * 2 ; }`, `f ( : [ ] { n * 4 ; }; f ( : [ ] { n - 1 ; }`, false},
		{"a list, one gone", `f ( { : [ ] { n + 7 ; }; f ( { , : [ ] { n * 2 ; }`, `f ( { : [ ] { n * 4 ; }; f ( { , : [ ] { n - 1 ; }`, false},
		{"nothing in common", `f ( : [ ] { n + 7 ; }; f ( : [ ] { n * 2 ; }`, `f ( : [ ] { x ( ) ; }; f ( : [ ] { y ( ) ; }`, false},
		{"all alike", `f ( : [ ] { n + 7 ; }; f ( : [ ] { n + 7 ; }`, `f ( : [ ] { n * 2 ; }; f ( : [ ] { n * 2 ; }`, true},
		{"macros, one gone", ` : ADD ( "a" , n + 7 ) }; ADD ( "a" , n + 7 ) : ADD ( "b" , n * 2 ) }`, ` : ADD ( "b" , n * 4 ) }; ADD ( "b" , n * 4 ) : ADD ( "c" , n - 1 ) }`, false},
	} {
		was, ids := read(c.was)
		is, _ := read(c.is)
		if got := stayed(was, is, ids); got != c.same {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	unknown, _ := read(ones)
	is, ids := read(ones)
	for _, id := range ids {
		unknown[id] = obj.Lambda{}
	}
	if stayed(unknown, is, ids) || !stayed(unknown, is, ids[:1]) {
		t.Error("two lambdas without their source")
	}
}
