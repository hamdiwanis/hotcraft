package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
)

var le = binary.LittleEndian

// A place is in a section of the program, counted from 1.
type place struct {
	section uint16
	off     uint32
}

// publics reads the places of all symbols that more than one file can use from a PDB.
func publics(path string) (map[string]place, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	const magic = "Microsoft C/C++ MSF 7.00\r\n\x1aDS\x00\x00\x00"
	if len(b) < 56 || !bytes.HasPrefix(b, []byte(magic)) {
		return nil, errors.New(path + " isn't a PDB")
	}
	block, size, at := le.Uint32(b[32:]), le.Uint32(b[44:]), le.Uint32(b[52:])
	count := func(n uint32) uint32 { return (n + block - 1) / block }
	join := func(list []byte, size uint32) (out []byte) {
		for i := range count(size) {
			n := le.Uint32(list[4*i:])
			out = append(out, b[n*block:(n+1)*block]...)
		}
		return out[:size]
	}
	dir := join(b[at*block:], size)
	streams := make([][]byte, le.Uint32(dir))
	sizes, lists := dir[4:], dir[4+4*len(streams):]
	for i := range streams {
		size := le.Uint32(sizes[4*i:])
		if size == 1<<32-1 {
			size = 0
		}
		streams[i] = join(lists, size)
		lists = lists[4*count(size):]
	}
	const debugInformation, public = 3, 0x110e
	out := map[string]place{}
	for s := streams[le.Uint16(streams[debugInformation][20:])]; len(s) >= 4; {
		n := 2 + int(le.Uint16(s))
		if le.Uint16(s[2:]) == public {
			name, _, _ := bytes.Cut(s[14:n], []byte{0})
			out[string(name)] = place{le.Uint16(s[12:]), le.Uint32(s[8:])}
		}
		s = s[n:]
	}
	return out, nil
}
