//go:build unix

package lelu

import (
	"errors"
	"syscall"
)

// processAlive reports whether a process with this PID exists. Signal 0 sends
// nothing; EPERM means it exists but belongs to another user.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
