// Package auditlog is the hash-chained JSONL audit trail shared by agentd-hub
// and the daemon (design team-channels §14).
package auditlog

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultMaxBytes is the size past which the file is rotated once.
const DefaultMaxBytes = 20 << 20

func hashHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Log is the hash-chained audit trail (design §14): JSONL, 0600, each
// line carries prev = hex SHA-256 of the previous line (without its newline);
// past maxBytes the file is rotated once to audit.log.1 and the new file's
// first line chains to the rotated file's last line. Callers never pass
// codes, keys, signatures, bodies or texts.
type Log struct {
	path     string
	maxBytes int64
	now      func() time.Time

	mu   sync.Mutex
	last string
}

func Open(path string, maxBytes int64, now func() time.Time) *Log {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	a := &Log{path: path, maxBytes: maxBytes, now: now}
	if h, ok := lastLineHash(path); ok {
		a.last = h
	} else if h, ok := lastLineHash(path + ".1"); ok {
		a.last = h
	}
	return a
}

// lastLineHash returns the hash of a file's last non-empty line.
func lastLineHash(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	b = bytes.TrimRight(b, "\n")
	if len(b) == 0 {
		return "", false
	}
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	return hashHex(b), true
}

// write appends one entry; errors are returned to be logged by the caller.
func (a *Log) Write(event string, fields map[string]any) error {
	rec := map[string]any{}
	for k, v := range fields {
		rec[k] = v
	}
	rec["time"] = a.now().UTC().Format(time.RFC3339)
	rec["event"] = event
	a.mu.Lock()
	defer a.mu.Unlock()
	rec["prev"] = a.last
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return err
	}
	if st, err := os.Stat(a.path); err == nil && st.Size()+int64(len(line))+1 > a.maxBytes {
		if err := os.Rename(a.path, a.path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		a.last = hashHex(line)
	}
	return err
}

// Verify checks the hash chain of a hub audit log (the rotated
// audit.log.1 first, when present, then audit.log) and returns how many lines
// it holds. The first line of the oldest file is not checked (its
// predecessor was rotated away).
func Verify(path string) (int, error) { return VerifyEach(path, nil) }

// VerifyEach is Verify calling fn (when not nil) with every verified line.
func VerifyEach(path string, fn func(line []byte)) (int, error) {
	files := []string{path + ".1", path}
	prev, first, n := "", true, 0
	for _, p := range files {
		f, err := os.Open(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return n, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			var rec struct {
				Prev *string `json:"prev"`
			}
			if err := json.Unmarshal(line, &rec); err != nil || rec.Prev == nil {
				_ = f.Close()
				return n, fmt.Errorf("audit: %s line %d: not an audit entry", p, n+1)
			}
			if !first && *rec.Prev != prev {
				_ = f.Close()
				return n, fmt.Errorf("audit: %s: chain broken at entry %d (first broken line)", p, n+1)
			}
			first = false
			if fn != nil {
				fn(line)
			}
			prev = hashHex(line)
			n++
		}
		err = sc.Err()
		_ = f.Close()
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
