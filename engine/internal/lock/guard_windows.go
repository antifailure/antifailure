//go:build windows

package lock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryGuard takes the reclaim guard if nobody has it, without waiting.
//
// It reports false with no error when another holder has it, and an error
// when this filesystem cannot lock at all. LockFileEx is the Windows
// counterpart of flock: the lock belongs to the handle, so two goroutines of
// one process, each with the file open, exclude each other as two processes
// do.
func tryGuard(f *os.File) (bool, error) {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return false, nil
	default:
		return false, err
	}
}

// releaseGuard unlocks the guard before its handle is closed. Closing would
// release it too, but Windows does not say how soon, and the next reclaim is
// already asking.
func releaseGuard(f *os.File) {
	var overlapped windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &overlapped)
}
