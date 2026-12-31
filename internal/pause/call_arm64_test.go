package pause

import (
	"encoding/binary"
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
