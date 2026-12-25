//go:build !darwin && !(linux && amd64)

package attach

import (
	"errors"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

type target struct{}

// Open fails: loading the agent depends on the system and the CPU.
func Open(pid int) (*Target, error) {
	return nil, errors.New("hcc attach doesn't work on this kind of machine yet; start the program with hcc run")
}

func (t *Target) Load(lib string) (*agent.Conn, error) { return nil, errors.ErrUnsupported }
func (t *Target) Wait()                                {}
func (t *Target) Close()                               {}
