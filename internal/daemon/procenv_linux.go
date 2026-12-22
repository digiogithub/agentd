//go:build linux

package daemon

import (
	"bytes"
	"os"
	"strconv"
)

// procEnvSet reports whether process pid started with a non-empty
// environment variable key (/proc/<pid>/environ: the environment at exec,
// readable for processes of the same user). Best effort: false when it
// cannot be read.
func procEnvSet(pid int, key string) bool {
	return procEnvValue(pid, key) != ""
}

// procEnvValue returns the value of the environment variable key that
// process pid started with ("" when unset or unreadable).
func procEnvValue(pid int, key string) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return ""
	}
	prefix := []byte(key + "=")
	for kv := range bytes.SplitSeq(b, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, prefix); ok {
			return string(v)
		}
	}
	return ""
}

// descendants returns pid and its descendant processes, breadth first, at
// most max of them (parents read from /proc/*/stat). Best effort: a process
// that cannot be read is left out.
func descendants(pid, max int) []int {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return []int{pid}
	}
	children := map[int][]int{}
	for _, d := range ents {
		p, err := strconv.Atoi(d.Name())
		if err != nil || p <= 1 {
			continue
		}
		if pp, err := parentPID(p); err == nil {
			children[pp] = append(children[pp], p)
		}
	}
	out := []int{pid}
	for i := 0; i < len(out) && len(out) < max; i++ {
		for _, c := range children[out[i]] {
			if len(out) >= max {
				break
			}
			out = append(out, c)
		}
	}
	return out
}
