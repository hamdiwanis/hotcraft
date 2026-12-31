package session

import "github.com/hamdiwanis/hotcraft/internal/pause"

func traced(pid int) bool { return pause.Traced(pid) }

func stopped(pid int) bool { return pause.Stopped(pid) }
