package watch

import "testing"

func mute(*testing.T, *Files) func() { return func() {} }

func flush(*testing.T, []byte) {}
