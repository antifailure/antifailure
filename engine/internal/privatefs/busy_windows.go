package privatefs

import (
	"errors"

	"golang.org/x/sys/windows"
)

// busy reports that somebody else has the file open right now.
func busy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
