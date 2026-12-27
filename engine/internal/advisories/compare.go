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
	err            error
	base           lockfiles
	replaced       map[moduleUse]bool
	changedInclude map[string]bool
	then           map[string][]*vulnerability
	// uncovered is what nobody could answer for on the base, by lockfile, and
	// under "" what the lockfiles the change removes had.
	uncovered map[string]map[string]int
	// gone is what the lockfiles the change removes had, and unreadable those of
	// them nobody could read.
	gone       []*vulnerability
	uncertain  map[string]map[key]bool
	unreadable []string
}

// compareWith reads the lockfiles of the commit the change started from.
func compareWith(ctx context.Context, top, base string, head lockfiles, db database) comparison {
	t, err := commitTree(ctx, top, base)
	if err != nil {
		return comparison{err: err}
	}
	c := comparison{
		base: collect(t), replaced: head.replaced, changedInclude: map[string]bool{},
		then: map[string][]*vulnerability{}, uncovered: map[string]map[string]int{},
		uncertain: map[string]map[key]bool{},
	}
	for _, file := range c.base.files {
		at := file.root
		if !head.exists[at] {
			at = ""
		}
		doubt := func(k key) {
			if c.uncertain[at] == nil {
				c.uncertain[at] = map[key]bool{}
			}
			c.uncertain[at][k] = true
		}
		for _, name := range union(file.unclear, file.mismatched) {
			eco := language(file.path)
			doubt(key{eco, normalName(eco, name)})
		}
		for _, p := range file.packages {
			if !parseVersion(p.ecosystem, p.version).ok || c.base.replaced[moduleUse{file.root, p.name}] {
				doubt(p.key())
			}
		}
		found := db.match(file)
		c.then[file.root] = append(c.then[file.root], found...)
		if !head.exists[file.root] {
			c.gone = append(c.gone, found...)
		}
	}
	for use, fingerprint := range c.base.unread {
		// Without bytes to compare, we cannot establish that the file stayed the same.
		if fingerprint != "" && head.unread[use] == fingerprint {
			continue
		}
		c.changedInclude[use.root] = true
		if !head.exists[use.root] {
			c.base.failed[use.root] = "an included requirements file could not be read"
		}
	}
	for path := range c.base.failed {
		if !head.exists[path] && parserFor(path) != nil && !c.base.constraints[path] {
			c.unreadable = append(c.unreadable, path)
		}
	}
	slices.Sort(c.unreadable)
	for _, u := range c.base.uncovered {
		at := u.path
		if !head.exists[at] {
			at = ""
		}
		if c.uncovered[at] == nil {
			c.uncovered[at] = map[string]int{}
		}
		for _, id := range u.ids {
			c.uncovered[at][id]++
		}
	}
	return c
}

// added is how many packages of u the change adds or alters. Everything counts
// as added when there is nothing to compare with.
func (c comparison) added(u uncovered) int {
	if c.err != nil || c.base.failed[u.path] != "" {
		return len(u.ids)
	}
	old := c.uncovered[""]
	if _, read := c.then[u.path]; read {
		old = c.uncovered[u.path]
	}
	n := 0
	for _, id := range u.ids {
		if old[id] == 0 {
			n++
		} else {
			old[id] -= 1
		}
	}
	return n
}

// unsure lists the advisories whose versions could not be read, with the package
// each is about. The database changes every hour, and one entry of it that somebody
// wrote in haste must not hold up every change of every project with that package.
// So those about a version that was here before the change are apart.
func (c comparison) unsure(files []lockfile, db database) (open, before []string) {
	had := map[string]map[pkg]bool{}
	if c.err == nil {
		for _, file := range c.base.files {
			if had[file.root] == nil {
				had[file.root] = map[pkg]bool{}
			}
			for _, p := range file.packages {
				had[file.root][p] = true
			}
		}
	}
	for _, file := range files {
		for _, p := range file.packages {
			for _, id := range db.unsure[p.key()] {
				line := []string{id + " about " + p.name}
				if had[file.root][p] {
					before = union(before, line)
				} else {
					open = union(open, line)
				}
			}
		}
	}
	return open, slices.DeleteFunc(before, func(s string) bool { return slices.Contains(open, s) })
}

// judge compares a lockfile with itself. One that is new is compared with every
// lockfile the change removes, so that moving a project, or going from npm to
// pnpm, brings nothing in. why is given when the answer is unknownSince.
func (c *comparison) judge(v *vulnerability) (answer verdict, why string) {
	if c.err != nil {
		return unknownSince, "the commit this change started from could not be read: " + oneLine(c.err.Error())
	}
	if reason, failed := c.base.failed[v.root]; failed && !c.base.constraints[v.root] {
		return unknownSince, fmt.Sprintf("%s could not be read there, because %s", display(v.root), reason)
	}
	if c.replaced[moduleUse{v.root, v.name}] {
		return unknownSince, "go.work replaces " + v.name + " in " + display(v.root)
	}
	old, compared := c.then[v.root]
	at := v.root
	if !compared {
		at = ""
		old = c.gone
	}
	if i := slices.IndexFunc(old, v.same); i >= 0 {
		// A removed lockfile accounts for one new copy of this advisory.
		if !compared {
			c.gone = slices.Delete(c.gone, i, i+1)
		}
		return wasBefore, ""
	}
	if c.changedInclude[v.root] {
		return unknownSince, display(v.root) + " previously included an unreadable file that changed or was removed"
	}
	if c.uncertain[at][v.key] {
		return unknownSince, "the earlier version of " + v.name + " could not be established"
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
