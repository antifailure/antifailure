package change

// diffArgs fix the form of the diff. A person can configure git to print one that
// ParseUnifiedDiff reads wrongly: without the a/ and b/ in front of each path,
// with a submodule as a list of its commits, or with paths from the directory it
// runs in.
var diffArgs = []string{
	"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", "--no-relative",
	"--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=none",
}

// WithRemoved adds to each rename the deletion of the old path. Moving code to
// where nothing reads it is taking code away, and the new path alone says prose.
// Whoever read the file there reads the deletion.
func WithRemoved(files []File) []File {
	out := files[:len(files):len(files)]
	for _, f := range files {
		if f.Status == StatusRenamed && f.OldPath != "" {
			if f.gone != nil {
				out = append(out, *f.gone)
				continue
			}
			out = append(out, File{Path: f.OldPath, Status: StatusDeleted, Opaque: f.Opaque, For: f.was})
		}
	}
	return out
}
