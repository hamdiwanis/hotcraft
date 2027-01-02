package layout

import (
	"reflect"
	"testing"
)

func TestLonger(t *testing.T) {
	old := Types{"array a": "int of [2,<nil>]", "array b": "int of [2,<nil>][3,<nil>]", "array c": "int of [2,<nil>]", "array d": "int of [2,<nil>]", "array e": "int of [2,<nil>]\nint of [3,<nil>]", "array g": "int of [2,<nil>]"}
	now := Types{"array a": "int of [3,<nil>]", "array b": "int of [2,<nil>][4,<nil>]", "array c": "long of [3,<nil>]", "array d": "int of [2,<nil>]", "array e": "int of [2,<nil>]\nint of [4,<nil>]", "array f": "int of [2,<nil>]", "array g": "int of [<nil>,1]"}
	if got, want := Longer(old, now), []string{"a", "g"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
