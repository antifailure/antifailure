package advisories

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// verdict is what comparing a vulnerability with the base says about the change.
type verdict int

const (
	broughtIn verdict = iota
	wasBefore
	// unknownSince is a comparison that could not be made. It never reads as
	// wasBefore: a lockfile nobody could read is no excuse.
	unknownSince
)

// comparison answers for one vulnerability at a time, so that a lockfile that
// cannot be read on the base costs only its own packages their answer.
type comparison struct {
	// err is why the base could not be read at all.
	err  error
	base lockfiles
	then map[string][]*vulnerability
	// gone is what the lockfiles the change removes had, and unreadable those of
	// them nobody could read.
	gone       []*vulnerability
	unreadable []string
}

// compareWith reads the lockfiles of the commit the change started from.
func compareWith(ctx context.Context, top, base string, head lockfiles, db database) comparison {
	t, err := commitTree(ctx, top, base)
	if err != nil {
		return comparison{err: err}
	}
	c := comparison{base: collect(t), then: map[string][]*vulnerability{}}
	for _, file := range c.base.files {
		found := db.match(file.path, file.packages)
		c.then[file.path] = found
		if !head.exists[file.path] {
			c.gone = append(c.gone, found...)
		}
	}
	for path := range c.base.failed {
		if !head.exists[path] {
			c.unreadable = append(c.unreadable, path)
		}
	}
	slices.Sort(c.unreadable)
	return c
}

// judge compares a lockfile with itself. One that is new is compared with every
// lockfile the change removes, so that moving a project, or going from npm to
// pnpm, brings nothing in. why is given when the answer is unknownSince.
func (c comparison) judge(v *vulnerability) (answer verdict, why string) {
	if c.err != nil {
		return unknownSince, "the commit this change started from could not be read: " + oneLine(c.err.Error())
	}
	if reason, failed := c.base.failed[v.path]; failed {
		return unknownSince, fmt.Sprintf("%s could not be read there, because %s", display(v.path), reason)
	}
	old, compared := c.then[v.path]
	if !compared {
		old = c.gone
	}
	if slices.ContainsFunc(old, v.same) {
		return wasBefore, ""
	}
	if !compared {
		for _, path := range c.unreadable {
			if language(path) == v.ecosystem {
				return unknownSince, fmt.Sprintf("%s, which the change removes, could not be read there, because %s", display(path), c.base.failed[path])
			}
		}
	}
	return broughtIn, ""
}

// language is the ecosystem of a lockfile, by its name.
func language(path string) string {
	switch base := path[strings.LastIndexByte(path, '/')+1:]; base {
	case "go.mod":
		return golang
	case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock":
		return npm
	}
	return pypi
}
