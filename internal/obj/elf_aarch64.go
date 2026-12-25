package obj

import (
	"debug/elf"
	"strings"
)

var aarch64 = map[elf.R_AARCH64]RelocKind{
	elf.R_AARCH64_ABS64:                       Abs64,
	elf.R_AARCH64_PREL32:                      Offset32,
	elf.R_AARCH64_PREL64:                      PCRel64,
	elf.R_AARCH64_CALL26:                      Call26,
	elf.R_AARCH64_JUMP26:                      Call26,
	elf.R_AARCH64_ADR_PREL_PG_HI21:            Page21,
	elf.R_AARCH64_ADD_ABS_LO12_NC:             PageOff12,
	elf.R_AARCH64_LDST8_ABS_LO12_NC:           PageOff12,
	elf.R_AARCH64_LDST16_ABS_LO12_NC:          PageOff12,
	elf.R_AARCH64_LDST32_ABS_LO12_NC:          PageOff12,
	elf.R_AARCH64_LDST64_ABS_LO12_NC:          PageOff12,
	elf.R_AARCH64_LDST128_ABS_LO12_NC:         PageOff12,
	elf.R_AARCH64_ADR_GOT_PAGE:                GOTPage21,
	elf.R_AARCH64_LD64_GOT_LO12_NC:            GOTPageOff12,
	elf.R_AARCH64_TLSIE_ADR_GOTTPREL_PAGE21:   TPPage21,
	elf.R_AARCH64_TLSIE_LD64_GOTTPREL_LO12_NC: TPPageOff12,
}

// Mapping reports whether a symbol only marks where code or data begins
// inside a section.
func Mapping(m elf.Machine, name string) bool {
	kind, _, _ := strings.Cut(name, ".")
	return m == elf.EM_AARCH64 && (kind == "$x" || kind == "$d")
}
