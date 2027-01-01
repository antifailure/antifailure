package privatefs

import (
	"os"
	"time"
)

// Replace renames from over to.
//
// Windows refuses that while anybody has to open for a moment: another af, a
// virus scanner, a backup. So a refusal of that kind is tried again for two
// seconds. A file that somebody really keeps open is still an error.
func Replace(from, to string) error {
	return replace(from, to, os.Rename, busy)
}

const (
	replaceTries = 100
	replacePause = 20 * time.Millisecond
)

func replace(from, to string, rename func(string, string) error, again func(error) bool) error {
	err := rename(from, to)
	for i := 1; i < replaceTries && err != nil && again(err); i++ {
		time.Sleep(replacePause)
		err = rename(from, to)
	}
	return err
}
