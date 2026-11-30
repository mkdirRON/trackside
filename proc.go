package main

import (
	"errors"
	"syscall"
)

// alive reports whether a process is still running. Signal 0 checks without
// sending anything; "permission denied" still means it exists.
func alive(pid int) bool {
	if pid <= 0 {
		return true
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
