//go:build !windows

package mount

import (
	"errors"

	"golang.org/x/sys/unix"
)

// alive reports whether a process with pid exists. EPERM means it does, run
// by another user.
func alive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
