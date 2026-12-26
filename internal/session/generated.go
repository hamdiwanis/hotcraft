package session

import (
	"io"
	"os"
	"regexp"
	"slices"
)

var (
	leading = regexp.MustCompile(`(?s)^(?:\s+|//[^\n]*|/\*.*?\*/)*`)
	noEdits = regexp.MustCompile(`(?i)\b(?:do not|don't) (?:edit|modify)\b|\bchanges?\b[^.]{0,40}\bwill be (?:lost|overwritten)\b`)
)

// generated reports whether a file says at its start that nobody should edit
// it.
func generated(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	return noEdits.Match(leading.Find(head[:n]))
}

// Generated reports whether a file isn't one that people edit, and all that uses
// it was compiled after its last change. A build that changed it needn't run again.
func (s *Session) Generated(file string) bool {
	if s.foreign[file] != "" || slices.Contains(s.unread.files, file) {
		return false
	}
	return written(s.units, file)
}

func written(units []*unit, file string) bool {
	if !generated(file) {
		return false
	}
	used := false
	for _, u := range units {
		if !slices.Contains(u.files(), file) {
			continue
		}
		used = true
		// What was compiled earlier may have it inside.
		if u.PCH != "" || u.Modular || len(u.objects) == 0 || slices.ContainsFunc(u.objects, func(o string) bool {
			fi, err := os.Stat(o)
			return err != nil || len(newer([]string{file}, fi.ModTime())) > 0
		}) {
			return false
		}
	}
	return used
}
