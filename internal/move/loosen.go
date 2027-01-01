package move

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

var (
	armAddr   = regexp.MustCompile(`^add\t(x\d+), sp, (\d+)$`)
	armMore   = regexp.MustCompile(`^add\t(x\d+), (x\d+), (\d+)$`)
	armSP     = regexp.MustCompile(`^mov\t(x\d+), sp$`)
	armAccess = regexp.MustCompile(`^((?:ld|st)\w+\t.+), \[sp(?:, (\d+))?\]$`)
	armRecord = regexp.MustCompile(`^\.cfi_offset 29, -(\d+)$`)
	armX16    = regexp.MustCompile(`\b[xw]16\b`)
	armLeave  = regexp.MustCompile(`^(mov\tx1[23], .*|movk\tx1[23], .*|add\tsp, sp, .*)$`)
)

// loosenArm64 gives every offset from the stack pointer 24 bits. The function
// finds its caller's frame from x29, and so do those who follow exceptions. How
// far that is stands in the unwind information, where Unwind changes it.
func loosenArm64(asm, name string) string {
	var out strings.Builder
	lines := strings.SplitAfter(asm, "\n")
	code := func(i int) string {
		s, _, _ := strings.Cut(lines[i], "//")
		return strings.TrimSpace(s)
	}
	from, to, record := -1, len(lines), ""
	for i := range lines {
		switch s := code(i); {
		case from < 0 && strings.HasPrefix(mangle.Plain(lines[i]), name+":"):
			from = i
		case from >= 0 && strings.HasPrefix(s, ".size") && strings.Contains(mangle.Plain(s), name):
			to = i
		case from >= 0 && record == "":
			if m := armRecord.FindStringSubmatch(s); m != nil {
				record = m[1]
			}
			continue
		default:
			continue
		}
		if to < len(lines) {
			break
		}
	}
	size, _ := strconv.ParseUint(record, 10, 24)
	if from < 0 || size == 0 {
		return asm
	}
	emit := func(format string, args ...any) { fmt.Fprintf(&out, "\t"+format+"\n", args...) }
	far := func(reg, off string) {
		n, _ := strconv.ParseUint(off, 10, 24)
		emit("add\t%s, sp, %d, lsl 12", reg, n>>12)
		emit("add\t%s, %s, %d", reg, reg, n&0xfff)
	}
	user, leaves := false, false
	for i := 0; i < len(lines); i++ {
		s := code(i)
		user = user && s != "#NO_APP" || s == "#APP"
		if i > from && i < to && !user && (armX16.MatchString(s) || leaves && s == "#APP") {
			return asm
		}
		switch {
		case s == ".cfi_sections\t.debug_frame": // Unwind corrects .eh_frame
			continue
		case i < from || i >= to || user:
		case s == ".cfi_startproc":
			out.WriteString(lines[i])
			emit(".cfi_escape %s", strings.ReplaceAll(strings.Trim(fmt.Sprintf("% #x", callers(size)), " "), " ", ", "))
			continue
		case strings.HasPrefix(s, ".cfi_") && !strings.HasPrefix(s, ".cfi_personality") && !strings.HasPrefix(s, ".cfi_lsda") &&
			s != ".cfi_endproc" && s != ".cfi_negate_ra_state" && s != ".cfi_window_save" && s != ".cfi_b_key_frame":
			continue
		case leaves && s == "ret":
			leaves = false
			out.WriteString(lines[i])
			emit(".cfi_restore_state")
			continue
		case leaves && armLeave.MatchString(s):
			continue
		case leaves && (s == "" || strings.HasPrefix(s, ".") || s == "hint\t29" || s == "autiasp"):
		case leaves:
			return asm
		case strings.HasPrefix(s, "ldp\tx29, x30, [sp"):
			leaves = true
			emit(".cfi_remember_state")
			emit("add\tx16, x29, %d, lsl 12", size>>12)
			emit("add\tx16, x16, %d", size&0xfff)
			emit("ldp\tx29, x30, [x29]")
			emit(".cfi_def_cfa 16, 0")
			emit(".cfi_restore 29")
			emit(".cfi_restore 30")
			emit("mov\tsp, x16")
			emit(".cfi_def_cfa 31, 0")
			continue
		case strings.HasPrefix(s, "stp\tx29, x30, "), strings.HasPrefix(s, "add\tx29, "):
		default:
			if m := armSP.FindStringSubmatch(s); m != nil && m[1] != "x29" {
				far(m[1], "0")
				continue
			}
			if m := armAddr.FindStringSubmatch(s); m != nil {
				if next := armMore.FindStringSubmatch(code(min(i+1, len(lines)-1))); next != nil && next[1] == m[1] && next[2] == m[1] && len(m[2]) > 3 {
					a, _ := strconv.Atoi(m[2])
					b, _ := strconv.Atoi(next[3])
					if a%4096 == 0 {
						m[2] = strconv.Itoa(a + b)
						i++
					}
				}
				far(m[1], m[2])
				continue
			}
			if m := armAccess.FindStringSubmatch(s); m != nil {
				far("x16", m[2])
				emit("%s, [x16]", m[1])
				continue
			}
		}
		out.WriteString(lines[i])
	}
	return out.String()
}

// callers is the unwind information of a function that Loosen changed: the
// caller's stack pointer was size above x29, and its x29 and the return address
// are where x29 points.
func callers(size uint64) []byte {
	const defCFA, expression, breg29 = 0x0c, 0x10, 0x8d
	return []byte{defCFA, 29, byte(size) | 0x80, byte(size>>7) | 0x80, byte(size>>14) | 0x80, byte(size >> 21 & 0x7f),
		expression, 29, 2, breg29, 0, expression, 30, 2, breg29, 8}
}

// Unwind corrects the unwind information of the function that Arrange made, in
// that of the compile it was made from.
func (f *Func) Unwind(fde []byte) {
	if !f.gnu || f.moved == nil {
		return
	}
	now := callers(uint64(-f.fp))
	if i := bytes.Index(fde, now[6:]); i >= 6 {
		copy(fde[i-6:], now)
	}
}
