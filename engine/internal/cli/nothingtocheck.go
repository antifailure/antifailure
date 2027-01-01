package cli

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether a change is nothing but plain prose, which is the one kind that af ci
// and af test answer without starting an environment.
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
	top, err := projectgit.Output(ctx, e.WorkDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	root := strings.TrimRight(string(top), "\r\n")
	files, ok := changedProse(ctx, root, pr.BaseSHA, false)
	if !ok {
		return ""
	}
	if mayBeRead(ctx, e, root, files) || hasReader(ctx, change.Source{Root: projectFolder(e, root), Base: pr.BaseSHA, Getenv: e.Getenv}) {
		return ""
	}
	return nothingButProse
}

// nothingToCheckOnDisk is the same question for af test, which measures the files
// as they are on disk against the branch they will be merged into.
//
// In a pull request job both are asked. The exit status is a check on the commit
// there, so what af ci would run, this runs.
func nothingToCheckOnDisk(ctx context.Context, e *Env) string {
	if pr, err := ghevent.Read(e.Getenv); (err != nil || pr != nil) && nothingToCheck(ctx, e) == "" {
		return ""
	}
	if !onlyProseOnDisk(ctx, e, e.Getenv) {
		return ""
	}
	// Another CI system can name a target that is not the default branch. The result
	// stays with the commit there too, so the change also has to be prose from the
	// branch that is taken when no system names one.
	// AF_BASE_BRANCH names one on a system that is not read.
	named := func(job codehost.Job) bool { return job.Known() || e.Getenv(codehost.BaseBranchEnv) != "" }
	if job := codehost.Read(e.Getenv); named(job) && job.System != codehost.GitHubActions && job.Base != "" {
		unnamed := func(name string) string {
			if name == "GITHUB_BASE_REF" {
				return e.Getenv(name)
			}
			return ""
		}
		if !onlyProseOnDisk(ctx, e, unnamed) {
			return ""
		}
	}
	return nothingButProse
}

// onlyProseOnDisk reports whether the files on disk differ from the base branch that
// getenv names in nothing but prose that no check reads.
func onlyProseOnDisk(ctx context.Context, e *Env, getenv func(string) string) bool {
	root := gitRoot(e.WorkDir)
	name, err := change.ResolveBase(ctx, root, getenv)
	if err != nil {
		return false
	}
	base, err := projectgit.Output(ctx, root, "rev-parse", "--verify", "--quiet", name+"^{commit}")
	if err != nil {
		return false
	}
	files, ok := changedProse(ctx, root, strings.TrimSpace(string(base)), true)
	return ok && !mayBeRead(ctx, e, root, files) &&
		!hasReader(ctx, change.Source{Root: projectFolder(e, root), WorkingTree: true, Getenv: getenv})
}

// hasReader reports whether one of the checks that read the change itself wants a
// file of it, or whether that cannot be established. The names said prose, and a
// name is not the last word: docs/run.md can begin with #!/bin/sh, and a rule of
// the project can call a folder of prompts code. The code review reads both, so
// "no check reads it" would be false, and it asks here what the review asks.
func hasReader(ctx context.Context, of change.Source) bool {
	files, _, _, truncated, err := change.Read(ctx, of)
	return err != nil || truncated || slices.ContainsFunc(files, func(f change.File) bool {
		return len(f.For) > 0 || f.Hides || f.LeftOut
	})
}

// projectFolder is where the manifest is, which is where the rules of the project
// are looked for on the base. It can be a folder of the repository. The change is
// read as a whole from there too.
func projectFolder(e *Env, root string) string {
	if file, err := manifest.Find(e.WorkDir); err == nil {
		return filepath.Dir(file)
	}
	return root
}

// changedProse lists what the pull request changes when all of it is prose, and
// is false when any of it is not, when nothing changed, or when git cannot say.
//
// base is the commit GitHub named, by its full hash. A branch name could be
// answered by a tag of the same name, or by another branch when the right one is
// not in the checkout. The raw format carries the file modes, so a link, a
// submodule and a change of mode show. Renames are off, so a moved file is an
// entry under its old name and another under its new one.
//
// onDisk reads the files as they are on disk instead of the commit, with the new
// ones git has not been told about.
func changedProse(ctx context.Context, root, base string, onDisk bool) ([]string, bool) {
	if !fullHash.MatchString(base) {
		return nil, false
	}
	git := func(args ...string) (string, bool) {
		cmd, err := projectgit.Command(ctx, root, args...)
		if err != nil {
			return "", false
		}
		cmd.Env = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1")
		out, err := cmd.Output()
		return string(out), err == nil
	}
	// One merge base. With several, a diff against one of them can leave out what
	// the merge brings in.
	from, ok := git("merge-base", "--all", base, "HEAD")
	if from = strings.TrimSpace(from); !ok || !fullHash.MatchString(from) {
		return nil, false
	}
	diff := func(what ...string) (string, bool) {
		return git(append(append([]string{"diff", "--raw", "-z", "--no-renames", "--no-relative", "--no-abbrev",
			"--no-ext-diff", "--ignore-submodules=none"}, what...), "--")...)
	}
	var out string
	var files []string
	if onDisk {
		// What is staged can differ from what is on disk, and either can be what is
		// committed next.
		var staged string
		if out, ok = diff(from); ok {
			staged, ok = diff("--cached", from)
			out += staged
		}
		if !ok {
			return nil, false
		}
		files, ok = newProse(git, root)
	} else {
		out, ok = diff(from, "HEAD")
	}
	if !ok || out == "" && len(files) == 0 {
		return nil, false
	}

	// A link anywhere in the tree is another name for some file. What a check or a
	// service reads through it is not the name that changed, so with one present
	// the names prove nothing.
	if hasLink(git, "ls-tree", "-r", "-z", "HEAD") || onDisk && hasLink(git, "ls-files", "-s", "-z") {
		return nil, false
	}

	// ":<old mode> <new mode> <old hash> <new hash> <status>", then the name.
	if out == "" {
		return files, true
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, false
	}
	const absent, regular = "000000", "100644"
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

// hasLink reports whether a listing of files with their modes has a link in it, or
// could not be made.
func hasLink(git func(...string) (string, bool), listing ...string) bool {
	tree, ok := git(listing...)
	return !ok || strings.HasPrefix(tree, "120000 ") || strings.Contains(tree, "\x00120000 ")
}

// newProse lists the files git has not been told about when each is a plain file
// of prose. git names a repository inside this one as a directory.
func newProse(git func(...string) (string, bool), root string) ([]string, bool) {
	out, ok := git("ls-files", "--others", "--exclude-standard", "-z")
	if !ok {
		return nil, false
	}
	var files []string
	for _, f := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if f == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil || !isProse(f) || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 && runtime.GOOS != "windows" {
			return nil, false
		}
		files = append(files, f)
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
