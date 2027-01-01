package attach

import (
	"debug/elf"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const (
	machine        = elf.EM_AARCH64
	sysMemfdCreate = 279
	shadowStack    = "GCS"
)

func shadowed(_, tid int) bool { return pause.Shadowed(tid) }
