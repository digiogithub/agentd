// Package transcript reads the transcript files coding-agent harnesses write
// (Claude Code JSONL, Codex rollout JSONL) and decodes them into chat items.
// Read-only: files are opened O_RDONLY and never written. No daemon import.
// Plan: docs/plans/agentd/chat-transcript_plan.md.
package transcript

import (
	"bytes"
	"errors"
	"io"
	"os"
	"syscall"
)

// Limits of a Tail.
const (
	// InitialWindow is how much of an existing file is read the first time
	// (its tail): older history is left out.
	InitialWindow = 4 << 20
	// MaxLine: longer records (huge tool results) are skipped.
	MaxLine = 8 << 20
)

// Tail follows one append-only JSONL file from a byte offset and returns only
// complete lines, so a record being written is never decoded half.
type Tail struct {
	path    string
	off     int64
	dev     uint64
	ino     uint64
	started bool
	partial []byte // bytes of an unfinished line kept for the next read
	skip    bool   // discarding an over-long line up to its newline
}

// NewTail follows path; nothing is read until Read.
func NewTail(path string) *Tail { return &Tail{path: path} }

// Path is the followed file.
func (t *Tail) Path() string { return t.path }

// Read returns the complete lines appended since the last call. reset is true
// when the file was replaced or truncated (or on the first read): the caller
// drops what it decoded before and starts over with these lines.
func (t *Tail) Read() (lines [][]byte, reset bool, err error) {
	f, err := os.Open(t.path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, errors.New("transcript: not a regular file")
	}
	var dev, ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		dev, ino = uint64(st.Dev), uint64(st.Ino)
	}
	size := fi.Size()
	if !t.started || dev != t.dev || ino != t.ino || size < t.off {
		reset = true
		t.started, t.dev, t.ino = true, dev, ino
		t.partial, t.skip = nil, false
		t.off = 0
		if size > InitialWindow {
			t.off = size - InitialWindow
			t.skip = true // the window starts inside a line
		}
	}
	if size == t.off {
		return nil, reset, nil
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, reset, err
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := f.Read(buf)
		t.off += int64(n)
		data := buf[:n]
		for len(data) > 0 {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				if !t.skip {
					t.partial = append(t.partial, data...)
					if len(t.partial) > MaxLine {
						t.partial, t.skip = nil, true
					}
				}
				break
			}
			if t.skip {
				t.skip = false
			} else {
				line := append(append([]byte(nil), t.partial...), data[:i]...)
				t.partial = nil
				if len(line) > 0 && len(line) <= MaxLine {
					lines = append(lines, line)
				}
			}
			data = data[i+1:]
		}
		if rerr == io.EOF {
			return lines, reset, nil
		}
		if rerr != nil {
			return lines, reset, rerr
		}
	}
}
