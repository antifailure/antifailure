// Package gitindex lists repository inputs for checks that use the Git index.
package gitindex

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// Files asks git for the index. The -z form is what survives a path with a
// space or a newline in it.
func Files(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w: %s", root, err, strings.TrimSpace(stderr.String()))
	}
	var files []string
	for p := range strings.SplitSeq(string(out), "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}
