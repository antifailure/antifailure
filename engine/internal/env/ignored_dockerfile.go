package env

import (
	"io"
	"os"
	slashpath "path"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/build"
)

// Docker sends the selected Dockerfile even when the source archive excludes
// it. Pass the instructions separately, like a generated build. Never relax
// the ignore rules for a directory or read an arbitrary ignored file.
func ignoredDockerfile(root, name string, ig *build.Ignore) string {
	base := strings.ToLower(slashpath.Base(name))
	if base != "dockerfile" && !strings.HasSuffix(base, ".dockerfile") && !strings.HasPrefix(base, "dockerfile.") {
		return ""
	}
	if excluded, _ := ig.Excluded(name, false); !excluded {
		return ""
	}
	tree, err := os.OpenRoot(root)
	if err != nil {
		return ""
	}
	defer func() { _ = tree.Close() }()
	for p := name; p != "."; p = slashpath.Dir(p) {
		if p == ".." || slashpath.IsAbs(p) || slashpath.Base(p) == build.StateDirName || slashpath.Base(p) == ".git" {
			return ""
		}
		st, err := tree.Lstat(p)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || p == name && !st.Mode().IsRegular() {
			return ""
		}
		if p != name {
			if _, err := tree.Lstat(slashpath.Join(p, ".git")); err == nil {
				return ""
			}
		}
	}
	f, err := tree.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(body) > limit || !strings.Contains(strings.ToUpper(string(body)), "FROM ") {
		return ""
	}
	return string(body)
}
