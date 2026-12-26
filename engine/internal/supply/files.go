package supply

import (
	"path"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// reader finds every place that a Python dependency file takes packages from
// besides PyPI. dir is the folder of the file, and open reads another file of
// the project, for the ones it pulls in.
type reader func(file, body string, open opener) ([]source, error)

// opener reads a file of the project on one side of the change.
type opener func(path string) (body string, found bool, err error)

// how a dependency file is read.
type how int

const (
	// unread is a kind this check has no rules for, and says so.
	unread how = iota
	// byLine is JSON of the npm family, read line by line.
	byLine
	// whole is a Python file, read whole on both sides of the change.
	whole
)

// howRead says how a file is read, by its name. Every kind that the change
// router calls a dependency file is either read or named in the report.
func howRead(file string) (how, reader) {
	switch strings.ToLower(path.Base(file)) {
	case "package.json", "package-lock.json", "npm-shrinkwrap.json":
		return byLine, nil
	case "pyproject.toml":
		return whole, readPyproject
	case "uv.lock":
		return whole, readUvLock
	case "poetry.lock":
		return whole, readPoetryLock
	case "pipfile":
		return whole, readPipfile
	case "pipfile.lock":
		return whole, readPipfileLock
	}
	if change.IsPipRequirements(file) {
		return whole, readRequirements
	}
	return unread, nil
}

// NotRead is the note that names the changed dependency files this check has no
// rules for, or empty when it has read them all.
func NotRead(files []string) string {
	var names []string
	for _, f := range files {
		if h, _ := howRead(f); h == unread {
			names = append(names, f)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return NotReadPrefix + names[0] + " changed, and nobody looked at where its packages come from."
	}
	return NotReadPrefix + strings.Join(names, ", ") + " changed, and nobody looked at where their packages come from."
}

// NotReadPrefix opens the note of NotRead. The name of a file is its author's
// choice, so it does not come first.
const NotReadPrefix = "Antifailure has no supply chain rules for these files yet: "
