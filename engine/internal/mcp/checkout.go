package mcp

import (
	"context"
	"os/exec"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/state"
)

// codeState is the code a run is about.
type codeState struct {
	// Commit is the full commit, or empty when git could not say.
	Commit string
	// Edited says files differ from the commit. It is also true when git could
	// not say, because then nobody knows.
	Edited bool
}

var fullCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// checkedOut reads the commit under root and whether files differ from it.
//
// The code under test must not be able to hide a difference. So a submodule
// counts whatever .gitmodules says about it, and only one thing is left out:
// untracked files in the folder where this project's state is kept.
func checkedOut(ctx context.Context, root string) codeState {
	at := codeState{Edited: true}
	head, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "HEAD^{commit}").Output()
	if err != nil {
		return at
	}
	if commit := strings.TrimSpace(string(head)); fullCommitPattern.MatchString(commit) {
		at.Commit = commit
	}
	// Where root is in the repository, because git names files from the top.
	prefix, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return at
	}
	changed, err := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain", "-z",
		"--untracked-files=normal", "--ignore-submodules=none", "--", ":/").Output()
	if err != nil {
		return at
	}
	own := "?? " + strings.TrimSuffix(string(prefix), "\n") + state.DirName + "/"
	at.Edited = false
	for _, entry := range strings.Split(string(changed), "\x00") {
		if entry != "" && !strings.HasPrefix(entry, own) {
			at.Edited = true
		}
	}
	return at
}

// through is what a run that began at s and ended at end checked. When anything
// changed in between, nobody knows which code it read.
func (s codeState) through(end codeState) codeState {
	s.Edited = s.Edited || end.Edited || s.Commit != end.Commit
	return s
}

// readFrom says whether every file that a run read is in the commit with the
// same content. It asks about the files themselves, because git status is silent
// about one that is ignored or marked as unchanged.
func (s codeState) readFrom(ctx context.Context, root string, files map[string]string) codeState {
	for path, read := range files {
		held, err := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "blob", s.Commit+":./"+path).Output()
		if err != nil || string(held) != read {
			s.Edited = true
			return s
		}
	}
	return s
}
