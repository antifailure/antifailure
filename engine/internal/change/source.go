package change

import (
	"bytes"
	"context"
	"os"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Source says where a diff comes from and what to measure it against.
//
// It lives here rather than in the orchestrator because reading a diff needs
// no environment: no image is built, no database is started, nothing is
// migrated. That is the whole argument for this command running first, and it
// is also why a repository with no antifailure.yaml can still be asked what a
// change touches. The answer in that case is every check reported unavailable,
// which is a true and useful thing to be told.
type Source struct {
	// Root is the repository to read the diff out of.
	Root string
	// Base is the ref the change is measured against. Empty asks the checkout,
	// which is what a pull request job wants.
	Base string
	// Head is the ref being measured, defaulting to HEAD.
	Head string
	// DiffPath reads a unified diff from a file instead of from git, for a
	// system that already has one and a checkout that may not have the base
	// ref.
	DiffPath string
	// WorkingTree measures the files as they are on disk, committed or not. Head
	// and DiffPath each name something else to measure, and win over it.
	WorkingTree bool
	// Rules are what the project says about its files. They count for a diff
	// from a file only. From git the base's own are taken, because a change can
	// edit the ones it brings.
	Rules *schema.Change
	// Getenv is how the base ref is discovered from the job's environment.
	// Nil falls back to the process environment.
	Getenv func(string) string
	// Progress is told what is being read, and may be nil.
	Progress func(string)
}

// Read returns the diff the source names, along with the refs it ended up
// using, so the report can say what was actually compared rather than what was
// asked for. Every file says who reads it, or why nobody does.
func Read(ctx context.Context, s Source) (files []File, base, head string, truncated bool, err error) {
	files, _, base, head, truncated, err = read(ctx, s)
	return files, base, head, truncated, err
}

func read(ctx context.Context, s Source) (files []File, rules *schema.Change, base, head string, truncated bool, err error) {
	getenv := s.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	base, head = s.Base, s.Head
	if head == "" {
		head = "HEAD"
	}

	if s.DiffPath != "" {
		body, rErr := os.ReadFile(s.DiffPath)
		if rErr != nil {
			return nil, nil, base, head, false, aferrors.Coded(aferrors.AFDET011,
				"path", s.DiffPath, "detail", rErr.Error())
		}
		files, truncated, err = parseDiff(bytes.NewReader(body), MaxFileBytes, MaxDiffBytes, func(_ int, f *File) bool {
			return len(readersOf(f.Path, f.Script, s.Rules)) > 0
		})
		if err != nil {
			return nil, nil, base, head, truncated, aferrors.Coded(aferrors.AFDET011,
				"path", s.DiffPath, "detail", err.Error())
		}
		assignReaders(files, s.Rules)
		// A diff read from a file carries no refs of its own, so the report
		// says only what the caller told it, and says nothing when the caller
		// said nothing. Inventing "HEAD" here would name a comparison that was
		// never made.
		return files, s.Rules, s.Base, s.Head, truncated, nil
	}

	if base == "" {
		full, err := ResolveBase(ctx, s.Root, getenv)
		if err != nil {
			return nil, nil, base, head, false, err
		}
		base = ShortBranch(full)
	}
	if s.WorkingTree && s.Head == "" {
		head = WorkingTree
	}
	if s.Progress != nil {
		shown := head
		if isCommitID(head) {
			shown = head[:12]
		}
		s.Progress("reading the diff between " + base + " and " + shown)
	}
	commit := head
	if head == WorkingTree {
		commit = "HEAD"
	}
	rules, rulesErr := rulesBefore(ctx, s.Root, base, commit)
	if head == WorkingTree {
		t, diskErr := treeOnDisk(ctx, s.Root)
		if diskErr != nil {
			return nil, nil, base, head, false, failedOnDisk(base, diskErr)
		}
		defer t.remove()
		ctx, commit = t.within(ctx), t.id
		files, truncated, err = t.changes(ctx, s.Root, base, rules)
	} else {
		files, truncated, err = FromGit(ctx, GitOptions{Dir: s.Root, Base: base, Head: head, Rules: rules})
	}
	if err != nil {
		return nil, nil, base, head, truncated, err
	}
	if err = rulesErr; err != nil {
		return nil, nil, base, head, truncated, aferrors.Coded(aferrors.AFDET010,
			"base", base, "head", head, "detail", "the project's change.rules on the base could not be read: "+err.Error())
	}
	readMovedIn(ctx, s.Root, files, rules, MaxFileBytes, MaxDiffBytes)
	readBytes(ctx, s.Root, files, rules, MaxFileBytes, MaxDiffBytes)
	assignReaders(files, rules)
	settleLinks(ctx, s.Root, commit, files, rules)
	readTakenAway(ctx, s.Root, files, rules, MaxFileBytes, MaxDiffBytes)
	return files, rules, base, head, truncated, nil
}

// ForRepo reads a diff and classifies it against a manifest.
//
// The manifest may be nil. That is not a degenerate case to be defended
// against but the first run in a repository nobody has configured yet: the
// facts about what the diff touches are all still true, and every check is
// reported unavailable with the reason being that there is no manifest. A
// command that refused to answer without one would be withholding the only
// part of this product that costs nothing to produce.
func ForRepo(ctx context.Context, m *schema.Manifest, s Source) (*Profile, error) {
	if m != nil {
		s.Rules = m.Change
	}
	files, rules, base, head, truncated, err := read(ctx, s)
	if err != nil {
		return nil, err
	}
	if m != nil {
		own := *m
		own.Change = rules
		m = &own
	}
	return Analyze(Options{
		Manifest: m, Base: base, Head: head, Files: files, Truncated: truncated,
	}), nil
}
