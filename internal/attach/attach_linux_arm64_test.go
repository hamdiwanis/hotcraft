package attach

const loaderPath = "/lib/ld-linux-aarch64.so.1"

// clears is a function that changes registers which the borrowed thread needs.
func clears() []byte {
	return []byte{
		0x00, 0xe4, 0x00, 0x6f, // movi v0.2d, #0
		0x08, 0xe4, 0x00, 0x6f, // movi v8.2d, #0
		0x1f, 0xe4, 0x00, 0x6f, // movi v31.2d, #0
		0xc0, 0x03, 0x5f, 0xd6, // ret
	}
}
