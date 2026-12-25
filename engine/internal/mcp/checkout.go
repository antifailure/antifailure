package mcp

import (
	"context"
	"maps"
	"os/exec"
	"regexp"
	"slices"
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
	// Files are the names of files that differ, from the top of the repository, as
	// git or the run gave them. They are not checked. Edited can be true with none.
	Files []string
	// prefix is where the project is in the repository, empty or with a slash at the end.
	prefix string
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
	at.prefix = strings.TrimSuffix(string(prefix), "\n")
	own := "?? " + at.prefix + state.DirName + "/"
	at.Edited = false
	entries := strings.Split(string(changed), "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if entry == "" || strings.HasPrefix(entry, own) {
			continue
		}
		at.Edited = true
		if len(entry) < 4 {
			continue
		}
		at.differs(entry[3:])
		// The old name of a renamed or copied file follows as an entry of its own.
		if strings.ContainsAny(entry[:2], "RC") {
			i++
		}
	}
	return at
}

// differs adds a file once.
func (s *codeState) differs(file string) {
	s.Edited = true
	if !slices.Contains(s.Files, file) {
		s.Files = append(s.Files, file)
	}
}

// through is what a run that began at s and ended at end checked. When anything
// changed in between, nobody knows which code it read.
func (s codeState) through(end codeState) codeState {
	s.Edited = s.Edited || end.Edited || s.Commit != end.Commit
	s.Files = slices.Clone(s.Files)
	for _, file := range end.Files {
		s.differs(file)
	}
	return s
}

// readFrom says whether every file that a run read is in the commit with the
// same content. It asks about the files themselves, because git status is silent
// about one that is ignored or marked as unchanged. The end of a line does not
// count, because git can write CRLF into the checkout and LF into the commit.
func (s codeState) readFrom(ctx context.Context, root string, files map[string]string) codeState {
	s.Files = slices.Clone(s.Files)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		held, err := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "blob", s.Commit+":./"+path).Output()
		if err != nil || withLF(string(held)) != withLF(files[path]) {
			s.differs(s.prefix + path)
		}
	}
	return s
}

func withLF(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// filePattern is a path without a space or a control character, so it cannot be a
// sentence.
var filePattern = regexp.MustCompile(`^[A-Za-z0-9_.@+/\[\]()-]{1,200}$`)

const maxFilesNamed = 5

// checkedFiles are the first names that look like a path, and how many there are.
func checkedFiles(files []string) (named []string, total int) {
	for _, file := range slices.Sorted(slices.Values(files)) {
		if name := resultRedactor.String(file); len(named) < maxFilesNamed && filePattern.MatchString(name) {
			named = append(named, name)
		}
	}
	return named, len(files)
}
