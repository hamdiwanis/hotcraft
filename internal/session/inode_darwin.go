package session

import "syscall"

// inode changes whenever a file does, even if its time is set back.
func inode(st *syscall.Stat_t) version { return version{int64(st.Ino), st.Ctimespec.Nano()} }
