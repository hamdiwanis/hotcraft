package main

import (
	"errors"
	"io"
	"os"
	"strings"
)

type printed struct {
	From string `json:"from"`
	File string `json:"file"`
	Text string `json:"text"`
}

// output returns the last lines that the program printed. hcc doesn't stand
// between the program and its terminal, so only a file has them.
func (r *runner) output(lines int) ([]printed, error) {
	if r.pid != 0 {
		return nil, errors.New("hcc didn't start this program, so it doesn't know where its output goes")
	}
	var out []printed
	var first os.FileInfo
	for i, f := range []*os.File{os.Stdout, os.Stderr} {
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if first != nil && os.SameFile(first, fi) {
			out[0].From = "stdout and stderr"
			continue
		}
		first = fi
		name, file, err := reopen(i + 1)
		if err != nil {
			return nil, err
		}
		text, err := lastLines(file, lines)
		file.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, printed{[]string{"stdout", "stderr"}[i], name, text})
	}
	if out == nil {
		return nil, errors.New("the program prints to a terminal or a pipe, where hcc can't read it. Start hcc with > FILE 2>&1 for that, and follow the file with tail -f FILE")
	}
	return out, nil
}

const mostOutput = 64 << 10

func lastLines(f *os.File, lines int) (string, error) {
	if lines <= 0 {
		lines = 100
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	from := max(0, size-mostOutput)
	b, err := io.ReadAll(io.NewSectionReader(f, from, mostOutput))
	if err != nil {
		return "", err
	}
	text := strings.ToValidUTF8(string(b), "\uFFFD")
	if from > 0 {
		_, rest, ok := strings.Cut(text, "\n")
		if ok {
			text = rest
		}
	}
	all := strings.SplitAfter(strings.TrimSuffix(text, "\n"), "\n")
	return strings.Join(all[max(0, len(all)-lines):], ""), nil
}
