//go:build !windows

package lock

import (
	"errors"
	"os"
	"syscall"
)

// tryGuard takes the reclaim guard if nobody has it, without waiting.
//
// It reports false with no error when another holder has it, or when the call
// was interrupted, and an error when this filesystem cannot lock at all. On a
// local filesystem the lock belongs to the open file and not to the process.
// On NFS, Linux serves it with a record lock, which belongs to the process, so
// holdReclaim keeps the reclaims of one process apart itself.
func tryGuard(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // a file descriptor fits an int
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK), errors.Is(err, syscall.EINTR):
		return false, nil
	default:
		return false, err
	}
}

// releaseGuard has nothing to do: closing the file is what lets the guard go.
func releaseGuard(*os.File) {}
