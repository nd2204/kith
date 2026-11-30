//go:build !windows

package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// Alive reports whether a process with pid exists. EPERM means it does, run
// by another user.
func Alive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
