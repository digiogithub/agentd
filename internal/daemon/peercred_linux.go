//go:build linux

package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// peerCred returns the pid and uid of the process on the other end of a unix
// socket (SO_PEERCRED: the process that called connect).
func peerCred(fd uintptr) (pid, uid int, err error) {
	cred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, -1, err
	}
	return int(cred.Pid), int(cred.Uid), nil
}

// parentPID returns the parent pid of pid from /proc/<pid>/stat.
func parentPID(pid int) (int, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, err
	}
	// Format: "pid (comm) state ppid ...": comm may contain spaces and
	// parentheses, so split after the last ')'.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, errors.New("malformed stat")
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 2 {
		return 0, errors.New("malformed stat")
	}
	ppid, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return 0, fmt.Errorf("malformed stat ppid: %w", err)
	}
	return ppid, nil
}

// procStart returns a key of pid's start time (/proc/<pid>/stat field 22,
// clock ticks since boot): with the pid it names one process, so a reused
// pid is told apart.
func procStart(pid int) (string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return "", errors.New("malformed stat")
	}
	// Fields after the comm start at field 3 (state); starttime is field 22.
	f := bytes.Fields(b[i+1:])
	if len(f) < 20 {
		return "", errors.New("malformed stat")
	}
	if f[0][0] == 'Z' || f[0][0] == 'X' {
		return "", errors.New("process is a zombie")
	}
	return string(f[19]), nil
}
