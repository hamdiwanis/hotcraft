//go:build !linux

package child

func processes() []process { return ps() }
