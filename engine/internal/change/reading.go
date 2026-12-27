package change

import (
	"context"
	"os/exec"
	"strings"
)

// diffArgs fix the form of the diff. A person can configure git to print one that
// ParseUnifiedDiff reads wrongly: without the a/ and b/ in front of each path,
// with a submodule as a list of its commits, or with paths from the directory it
// runs in.
var diffArgs = []string{
	"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", "--no-relative",
	"--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=none",
}

// submodule is the mode git gives a directory that is a repository of its own.
const submodule = "160000"

// reading is a change as git reports it.
type reading struct {
	files     []File
	truncated bool
}

// readGit reads the difference of a range in two forms and trusts the one that
// cannot be misread for which paths there are. The patch has the lines. The raw
// list has every path, ended by a zero byte, so a quote or a line break in a name
// cannot make one vanish.
func readGit(ctx context.Context, dir string, refs ...string) (reading, error) {
	git := func(form ...string) (string, error) {
		args := append([]string{"-C", dir}, diffArgs...)
		out, err := exec.CommandContext(ctx, "git", append(append(append(args, form...), refs...), "--")...).Output()
		return string(out), err
	}
	var r reading
	patch, err := git("--unified=0")
	if err != nil {
		return r, err
	}
	if r.files, r.truncated, err = ParseUnifiedDiff(strings.NewReader(patch)); err != nil {
		return r, err
	}
	raw, err := git("--raw", "-z", "--no-abbrev")
	if err != nil {
		return r, err
	}
	listed, whole := parseRaw(raw)
	r.truncated = r.truncated || !whole
	r.files = named(r.files, listed)
	return r, nil
}

// named gives the files of a patch the names of the raw list. Git writes both in
// the same order, and a header such as "a/a b/c b/a b/c" can be read two ways.
// When the two do not match file for file, every listed path that the patch did
// not give is added.
func named(patch, listed []File) []File {
	sections := 0
	for _, l := range listed {
		sections += l.sections
	}
	if sections == len(patch) {
		i := 0
		for _, l := range listed {
			for range l.sections {
				patch[i].Path, patch[i].OldPath, patch[i].Opaque = l.Path, l.OldPath, l.Opaque
				i++
			}
		}
		return patch
	}
	at := map[string]int{}
	for i, f := range patch {
		at[f.Path+"\x00"+f.OldPath] = i
	}
	for _, l := range listed {
		if i, read := at[l.Path+"\x00"+l.OldPath]; read {
			patch[i].Opaque = l.Opaque
			continue
		}
		// Named and not read. Its lines are unknown, as a binary file's are.
		l.Binary, l.sections = true, 0
		patch = append(patch, l)
	}
	return patch
}

// parseRaw reads git diff --raw -z. whole is false when some of it could not be
// read, and then nobody knows every path.
func parseRaw(raw string) (files []File, whole bool) {
	rest := strings.Split(raw, "\x00")
	// The list ends with a zero byte, so the last part is empty.
	if len(rest) > 0 && rest[len(rest)-1] == "" {
		rest = rest[:len(rest)-1]
	}
	for len(rest) > 0 {
		// ":100644 100644 <sha> <sha> R086"
		head := strings.Fields(strings.TrimPrefix(rest[0], ":"))
		if len(head) != 5 || !strings.HasPrefix(rest[0], ":") || len(rest) < 2 {
			return files, false
		}
		f := File{Path: rest[1], Status: StatusModified, sections: 1,
			Opaque: head[0] == submodule || head[1] == submodule}
		rest = rest[2:]
		switch head[4][0] {
		case 'A':
			f.Status = StatusAdded
		case 'D':
			f.Status = StatusDeleted
		case 'T':
			// A file that became a link is a deletion and a new file in the patch.
			f.sections = 2
		case 'R', 'C':
			if len(rest) == 0 {
				return append(files, f), false
			}
			if head[4][0] == 'C' {
				f.Status = StatusAdded
			} else {
				f.Status, f.OldPath = StatusRenamed, f.Path
			}
			f.Path, rest = rest[0], rest[1:]
		}
		files = append(files, f)
	}
	return files, true
}

// WithRemoved adds to each rename the deletion of the old path. Moving code to
// where nothing reads it is taking code away, and the new path alone says prose.
func WithRemoved(files []File) []File {
	out := files[:len(files):len(files)]
	for _, f := range files {
		if f.Status == StatusRenamed && f.OldPath != "" {
			out = append(out, File{Path: f.OldPath, Status: StatusDeleted, Opaque: f.Opaque})
		}
	}
	return out
}
