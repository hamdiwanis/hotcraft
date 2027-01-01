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
	elf.R_AARCH64_TLSLE_ADD_TPREL_HI12:        TPHigh12,
	elf.R_AARCH64_TLSLE_ADD_TPREL_LO12:        TPOff12,
	elf.R_AARCH64_TLSLE_ADD_TPREL_LO12_NC:     TPOff12,
	elf.R_AARCH64_TLSLE_LDST128_TPREL_LO12:    TPOff12,
	elf.R_AARCH64_TLSLE_LDST128_TPREL_LO12_NC: TPOff12,
	552:                                TPOff12, // R_AARCH64_TLSLE_LDST8_TPREL_LO12
	553:                                TPOff12,
	554:                                TPOff12, // LDST16
	555:                                TPOff12,
	556:                                TPOff12, // LDST32
	557:                                TPOff12,
	558:                                TPOff12, // LDST64
	559:                                TPOff12,
	elf.R_AARCH64_TLSDESC_ADR_PAGE21:   TLSDescPage21,
	elf.R_AARCH64_TLSDESC_LD64_LO12_NC: TLSDescOff12,
	elf.R_AARCH64_TLSDESC_ADD_LO12_NC:  TLSDescOff12,
	elf.R_AARCH64_TLSDESC_CALL:         TLSDescCall,
	elf.R_AARCH64_TLSGD_ADR_PAGE21:     TLSPairPage21,
	elf.R_AARCH64_TLSGD_ADD_LO12_NC:    TLSPairOff12,
}

// ThreadLocal reports whether a reference is to a thread-local.
func (k RelocKind) ThreadLocal() bool {
	switch k {
	case TPOffGOT32, TPPage21, TPPageOff12, TPOff32, TLSPair32, TLSModule32, TLSOff32,
		TPHigh12, TPOff12, TLSDescPage21, TLSDescOff12, TLSDescCall, TLSPairPage21, TLSPairOff12:
		return true
	}
	return false
}

// Mapping reports whether a symbol only marks where code or data begins
// inside a section.
func Mapping(m elf.Machine, name string) bool {
	kind, _, _ := strings.Cut(name, ".")
	return m == elf.EM_AARCH64 && (kind == "$x" || kind == "$d")
}
