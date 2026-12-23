package cli

import (
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether a pull request changes nothing but plain prose, which is the one kind
// of change af ci answers without starting an environment.
//
// It does not use the categories of af change. Those say which checks a file is
// likely to matter to, and a wrong guess there costs a line in a report. Here a
// wrong guess is a green check over a change nobody ran: requirements.txt was
// documentation by its ending, and so was everything under a folder named docs.
// So the question is narrow, the list is short, and whatever is not on it, or
// cannot be read, runs the full check. That costs minutes and is never wrong.

const nothingButProse = "Nothing was run, because this change touches only documentation, which no check reads."

var (
	fullHash   = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	proseEnds  = []string{".md", ".rst", ".adoc"}
	proseNames = []string{"LICENSE", "NOTICE", "CODE_OF_CONDUCT", "CONTRIBUTING", "SECURITY", "CHANGELOG"}
)

// isProse is by the exact name. README.MD runs the check, and that is fine.
func isProse(file string) bool {
	name := path.Base(file)
	return slices.Contains(proseNames, name) || slices.Contains(proseEnds, path.Ext(name))
}

// nothingToCheck is the sentence for the report, or empty when af ci has to run.
// The caller asks the fork gate first.
func nothingToCheck(ctx context.Context, e *Env) string {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil || pr == nil || !checkedOut(e, pr.HeadSHA) {
		return ""
	}
	// Only into the default branch. The result belongs to the commit, and not to
	// the pull request: code on a branch of one's own, a prose change opened
	// against that branch, and the green check would still be on the commit when
	// the pull request is pointed at main.
	if pr.BaseRef == "" || pr.BaseRef != pr.DefaultBranch {
		return ""
	}
	top, err := exec.CommandContext(ctx, "git", "-C", e.WorkDir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	root := strings.TrimRight(string(top), "\r\n")
	files, ok := changedProse(ctx, root, pr.BaseSHA)
	if !ok {
		return ""
	}
	if mayBeRead(ctx, e, root, files) {
		return ""
	}
	return nothingButProse
}

// changedProse lists what the pull request changes when all of it is prose, and
// is false when any of it is not, when nothing changed, or when git cannot say.
//
// base is the commit GitHub named, by its full hash. A branch name could be
// answered by a tag of the same name, or by another branch when the right one is
// not in the checkout. The raw format carries the file modes, so a link, a
// submodule and a change of mode show. Renames are off, so a moved file is an
// entry under its old name and another under its new one.
func changedProse(ctx context.Context, root, base string) ([]string, bool) {
	if !fullHash.MatchString(base) {
		return nil, false
	}
	git := func(args ...string) (string, bool) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
		out, err := cmd.Output()
		return string(out), err == nil
	}
	// One merge base. With several, a diff against one of them can leave out what
	// the merge brings in.
	from, ok := git("merge-base", "--all", base, "HEAD")
	if from = strings.TrimSpace(from); !ok || !fullHash.MatchString(from) {
		return nil, false
	}
	out, ok := git("diff", "--raw", "-z", "--no-renames", "--no-relative", "--no-abbrev",
		"--no-ext-diff", "--ignore-submodules=none", from, "HEAD", "--")
	if !ok || out == "" {
		return nil, false
	}

	// A link anywhere in the tree is another name for some file. What a check or a
	// service reads through it is not the name that changed, so with one present
	// the names prove nothing.
	tree, ok := git("ls-tree", "-r", "-z", "HEAD")
	if !ok || strings.HasPrefix(tree, "120000 ") || strings.Contains(tree, "\x00120000 ") {
		return nil, false
	}

	// ":<old mode> <new mode> <old hash> <new hash> <status>", then the name.
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, false
	}
	const absent, regular = "000000", "100644"
	var files []string
	for i := 0; i < len(fields); i += 2 {
		entry := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(entry) != 5 || !isProse(fields[i+1]) {
			return nil, false
		}
		for _, mode := range entry[:2] {
			if mode != absent && mode != regular {
				return nil, false
			}
		}
		files = append(files, fields[i+1])
	}
	return files, true
}

// mayBeRead reports whether something the manifest declares may read one of these
// prose files, or whether that cannot be established.
//
// A check without inputs reads everything, and one with inputs reads what they
// name. A service may serve the prose in the folder its source or its build
// context is, and with no context the build is given the directory that holds the
// manifest. When that folder is the whole repository, only the files at its top
// level, such as the README, are taken not to be served.
func mayBeRead(ctx context.Context, e *Env, root string, files []string) bool {
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return true
	}
	var m *schema.Manifest
	from := root
	if file, findErr := manifest.Find(e.WorkDir); findErr == nil {
		if m, err = manifest.Load(file); err != nil {
			return true
		}
		from = filepath.Dir(file)
	} else if !isNoManifest(findErr) {
		return true
	} else if d, draftErr := draftManifest(ctx, e, root); draftErr == nil {
		m = d.Manifest
	} else {
		// No manifest and no draft. That can mean an empty repository, or that
		// the application could not be recognised, and the two cannot be told
		// apart here.
		return true
	}

	// Through links, because a service named by a link serves its target.
	folder := func(name string) (string, bool) {
		dir, err := filepath.EvalSymlinks(filepath.Join(from, filepath.FromSlash(name)))
		if err != nil {
			return "", false
		}
		rel, err := filepath.Rel(top, dir)
		if err != nil {
			return "", false
		}
		if rel = filepath.ToSlash(rel); rel == ".." || strings.HasPrefix(rel, "../") {
			rel = "."
		}
		return rel, true
	}

	home, ok := folder("")
	if !ok {
		return true
	}
	for _, c := range m.Checks {
		if len(c.Inputs) == 0 {
			return true
		}
		for _, pattern := range c.Inputs {
			for _, f := range files {
				if home != "." {
					inside, found := strings.CutPrefix(f, home+"/")
					if !found {
						continue
					}
					f = inside
				}
				if hit, err := check.InputMatches(pattern, f); hit || err != nil {
					return true
				}
			}
		}
	}

	for _, s := range m.Services {
		named := []string{s.Path}
		if s.Build != nil && s.Build.Strategy != schema.BuildImage {
			named = append(named, s.Build.Context)
		}
		for _, n := range named {
			dir, ok := folder(n)
			if !ok {
				return true
			}
			for _, f := range files {
				if dir == "." && strings.Contains(f, "/") || strings.HasPrefix(f, dir+"/") {
					return true
				}
			}
		}
	}
	return false
}
