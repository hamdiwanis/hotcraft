// Package shared keeps one copy of strings that many object files have, such as
// the names of what a C++ header defines.
package shared

import (
	"strings"
	"sync"
)

var (
	mu  sync.Mutex
	all = map[string]string{}
)

func String(s string) string {
	mu.Lock()
	defer mu.Unlock()
	is, ok := all[s]
	if !ok {
		is = strings.Clone(s)
		all[is] = is
	}
	return is
}

// Keys returns the same map, with one copy of its keys, and of its values if
// they are strings.
func Keys[V any](m map[string]V) map[string]V {
	if m == nil {
		return nil
	}
	out := make(map[string]V, len(m))
	for k, v := range m {
		if s, ok := any(v).(string); ok {
			v = any(String(s)).(V)
		}
		out[String(k)] = v
	}
	return out
}
