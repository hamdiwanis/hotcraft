package compdb

// Split breaks a command line into words the way a POSIX shell does.
func Split(s string) ([]string, error) { return split(s) }
