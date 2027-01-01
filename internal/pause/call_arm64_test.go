package pause

import (
	"encoding/binary"
	"runtime"
	"testing"
)

func TestIsCall(t *testing.T) {
	for in, want := range map[uint32]bool{
		0x94000010: true,  // bl
		0xd63f0100: true,  // blr x8
		0xd73f0909: true,  // blraa x8, x9
		0xd73f0d09: true,  // blrab x8, x9
		0xd63f091f: true,  // blraaz x8
		0xd63f0d1f: true,  // blrabz x8
		0x14000010: false, // b
		0xd61f0100: false, // br x8
		0xd71f0909: false, // braa x8, x9
		0xd65f0bff: false, // retaa
		0xd65f03c0: false, // ret
	} {
		if got := isCall(binary.LittleEndian.AppendUint32(make([]byte, 4), in)); got != want {
			t.Errorf("%#x: %v", in, got)
		}
	}
}

func TestAbove(t *testing.T) {
	const (
		push, mov      = 0xa9bf7bfd, 0x910003fd // stp x29, x30, [sp, #-16]!; mov x29, sp
		save, sub      = 0xa9007bfd, 0xd10003ff // stp x29, x30, [sp]; sub sp, sp, #0
		str, cmp, next = 0xf90203ff, 0xeb2c63ff, 0x54ffffc1
	)
	for name, c := range map[string]struct {
		code []uint32
		want uint64
		sure bool
	}{
		"clang":                   {[]uint32{sub | 0x30<<10, save | 4<<15, mov | 0x20<<10}, 0, true},
		"clang, a large frame":    {[]uint32{0xa9be7bfd, 0xf9000bfc, mov, sub | 1<<22 | 2<<10}, 16, true},
		"gcc":                     {[]uint32{0xa9bd7bfd, mov, 0xb9001fe0}, 32, true},
		"gcc, signed":             {[]uint32{0xd503233f, 0xa9bd7bfd, mov}, 32, true},
		"gcc, arguments below it": {[]uint32{sub | 0x50<<10, save | 4<<15, mov | 0x20<<10}, 32, true},
		"gcc, 12 KB":              {[]uint32{0xd285e00c, 0xcb2c63ff, save, mov}, 0x2ef0, true},
		"gcc, 120 KB":             {[]uint32{sub | 1<<22 | 0x10<<10, str, 0xd29a9c0c, 0xcb2c63ff, save, mov}, 0x1d4d0, true},
		"gcc, 120 MB":             {[]uint32{0xd2a0e4ec, 0xcb2c63ec, sub | 1<<22 | 0x10<<10, str, cmp, next, sub | 0xe20<<10, save, mov}, 0x7270e10, true},
		"gcc, 120 MB, no checks":  {[]uint32{0xd281c40c, 0xf2a0e4ec, 0xcb2c63ff, save, mov}, 0x7270e10, true},
		"a breakpoint":            {[]uint32{0xd4200000, mov}, 0, runtime.GOOS == "darwin"},
		"no frame":                {[]uint32{sub | 0x20<<10, 0xb9000fe0, 0xd65f03c0}, 0, runtime.GOOS == "darwin"},
	} {
		var b []byte
		for _, in := range c.code {
			b = binary.LittleEndian.AppendUint32(b, in)
		}
		if got, sure := above(0x1000, memory{0x1000: b}); got != c.want || sure != c.sure {
			t.Errorf("%s: %#x, %v", name, got, sure)
		}
		code := binary.LittleEndian.AppendUint32(nil, 0x94000000) // bl, in the function before it
		code = append(append(code, b...), make([]byte, 64)...)
		if at := begin(0x2000+uint64(len(code)), memory{0x2000: code}); c.sure && c.want > 0 && at != 0x2004 {
			t.Errorf("%s: it begins at %#x", name, at)
		}
	}
}
