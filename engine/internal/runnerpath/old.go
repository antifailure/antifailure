package runnerpath

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// The runner in Home is a copy, and an update of af does not touch it. So a run
// can use the checks of an earlier version while af is new. Two builds between
// releases have the same version number, so the files are compared and not a number.

// OldNote begins the note of a run that used such a copy. The report finds the note
// by these words.
const OldNote = "The browser checks did not run with the runner that came with this af"

const (
	oldRemedy = " Run 'af runner install', then check again."
	// unfinished lies in Home while an install works on it. An install that was
	// interrupted leaves it there.
	unfinished = ".install-unfinished"
)

// ran are the files of a shipped runner that decide what it does.
var ran = []string{"src", "package.json", "package-lock.json", "tsconfig.json"}

// Old is a sentence that says why this runner is not the one that came with this af,
// and empty when it is. Only the copy in Home is judged. The runner of a checkout was
// chosen on purpose, and a runner beside the binary is the one that came with it.
func (s State) Old() string {
	if !s.installed() {
		return ""
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, unfinished)); err == nil {
		return "The last 'af runner install' did not finish in ~/.antifailure/runner."
	}
	shipped := Shipped()
	if shipped == "" {
		return ""
	}
	same, err := holds(s.Dir, shipped)
	switch {
	case err != nil:
		return "The copy in ~/.antifailure/runner could not be compared with it."
	case !same:
		return "The copy in ~/.antifailure/runner is from another version."
	}
	return ""
}

// OldNote is the note for a run that used this runner, and empty when there is
// nothing to say. It names no real path, because it reaches a pull request.
func (s State) OldNote() string {
	why := s.Old()
	if why == "" {
		return ""
	}
	return OldNote + ". " + why + oldRemedy
}

// Unknown reports that this is the copy in Home and that nothing came with this af to
// compare it with. A binary built from source is like that.
func (s State) Unknown() bool { return s.installed() && Shipped() == "" }

func (s State) installed() bool {
	home, err := Home()
	return s.Exists() && err == nil && resolvePath(s.Dir) == resolvePath(home)
}

// Shipped is the runner source that came with this af, and empty when none did.
func Shipped() string {
	dirs := besideTheBinary()
	// A link in a directory on the PATH has no runner beside it. Its target has.
	if self, err := executable(); err == nil {
		if real, err := filepath.EvalSymlinks(self); err == nil {
			dirs = append(dirs, beside(real)...)
		}
	}
	for _, d := range dirs {
		// af can sit in ~/.antifailure itself, and then the copy is its neighbor.
		if s := Inspect(d); s.Exists() && !s.installed() {
			return d
		}
	}
	return ""
}

// holds reports whether dir has every file of shipped, byte for byte. What dir has
// besides them, such as node_modules or a file an earlier version had, is not run.
func holds(dir, shipped string) (bool, error) {
	same := true
	for _, name := range ran {
		err := filepath.WalkDir(filepath.Join(shipped, name), func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && d == nil {
				// Not every release shipped every one of them.
				return nil
			}
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(shipped, path)
			if err != nil {
				return err
			}
			want, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			got, err := os.ReadFile(filepath.Join(dir, rel))
			if errors.Is(err, fs.ErrNotExist) {
				same = false
				return fs.SkipAll
			}
			if err != nil {
				return err
			}
			if !bytes.Equal(want, got) {
				same = false
				return fs.SkipAll
			}
			return nil
		})
		if err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// BeginInstall marks dir as being worked on, so that a run in the meantime and a run
// after an interrupted install both say so. The function it returns takes the mark
// away, once the files and the dependencies are in place.
func BeginInstall(dir string) (done func() error, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	mark := filepath.Join(dir, unfinished)
	if err := os.WriteFile(mark, nil, 0o644); err != nil {
		return nil, err
	}
	return func() error {
		// Another install into the same directory may have been quicker.
		if err := os.Remove(mark); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}, nil
}
