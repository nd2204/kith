package replicate

import (
	"errors"
	"syscall"
)

// busy reports whether err is Windows saying another process has the file
// open in a way that forbids this access: a reader blocks replacing the
// file, and a replace in progress blocks opening it. Both last a moment.
func busy(err error) bool {
	const errorSharingViolation syscall.Errno = 32
	return errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
