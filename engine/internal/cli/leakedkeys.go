package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/credentials"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// leakedKeyFindings looks for keys committed to the repository.
//
// It is a security family that af ci calls by itself, before anything else, and
// that is absent from the registry the other families are in. They need a
// running environment or a change to read. This one needs only the files, and
// run with the others it would say nothing on every run whose environment did
// not start. In both places it would report each key twice.
//
// It searches the files as they are checked out, so the change it asks about ends
// at HEAD. What --branch says is only a name, and a tag may bear it too.
func leakedKeyFindings(ctx context.Context, e *Env, gate report.Policy, run *report.Run) []report.Finding {
	fam := credentials.New(e.WorkDir, credentials.Options{
		Note:        func(note string) { run.Notes = append(run.Notes, note) },
		Touched:     func(ctx context.Context) (credentials.Touched, error) { return touchedFiles(ctx, e, "HEAD") },
		SinceTarget: func(ctx context.Context) (credentials.Touched, error) { return touchedSinceTarget(ctx, e) },
		SinceHere:   func(ctx context.Context) (credentials.Touched, error) { return touchedHere(ctx, e) },
	})
	reg := security.NewRegistry()
	reg.Register(fam)
	found, err := fam.Probe(ctx, security.Input{Policy: resolveSecurityPolicy(gate, reg), Clock: e.Clock})
	if err != nil {
		run.Notes = append(run.Notes, "the search for leaked keys did not finish: "+err.Error())
	}
	return found
}

// refusedRun reports what the file checks found before anything started.
func refusedRun(ctx context.Context, e *Env, run report.Run, output, jsonOutput string) error {
	run.Findings = filesWithoutPolicy(ctx, e, &run)
	if err := skippedRun(e, run, output, jsonOutput); err != nil {
		return err
	}
	return ciExit(run)
}

// nothingCheckedRun still runs both checks over the tracked files.
//
// The levels are the project's own. A project that raised one has asked for it on
// every change, and nothingToCheck has already refused a manifest that does not
// load, so without one there is none and the defaults hold.
func nothingCheckedRun(ctx context.Context, e *Env, run report.Run, output, jsonOutput string) error {
	gate := report.Configure(nil)
	if path, err := manifest.Find(e.WorkDir); err == nil {
		m, err := manifest.Load(path)
		if err != nil {
			return err
		}
		gate = report.Configure(m.Policy)
	}
	run.Findings = fileFindings(ctx, e, gate, &run)
	writeReport(e, run, output, jsonOutput)
	return ciExit(run)
}

// unusableManifest is a run whose manifest cannot be used. It exits with what is
// wrong with the manifest, or with a failure found in the files.
func unusableManifest(
	ctx context.Context, e *Env, cause error, branch, docsBase, output, jsonOutput string,
) error {
	run := report.Run{
		Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase,
		Skipped: "It could not be set up from antifailure.yaml: " + e.Redactor.String(validationDetail(cause)),
	}
	run.Findings = filesWithoutPolicy(ctx, e, &run)
	writeReport(e, run, output, jsonOutput)
	return stoppedExit(e, cause, run.Findings)
}

// fileFindings runs both file checks when there is no phase recorder. A change that
// comes here is only prose, so it has no cloud setup file to compare.
func fileFindings(ctx context.Context, e *Env, gate report.Policy, run *report.Run) []report.Finding {
	keys := leakedKeyFindings(ctx, e, gate, run)
	return append(keys, vulnerablePackageFindings(ctx, e, gate, run)...)
}

// filesWithoutPolicy checks a run that has no policy to go by. The
// only one there is sits in the files being checked, and on a fork those are a
// stranger's, so the levels are the defaults.
//
// Keep the key scanner's warnings as notes. Advisory findings carry their
// own indication of what could not be checked.
func filesWithoutPolicy(ctx context.Context, e *Env, run *report.Run) []report.Finding {
	var keys []report.Finding
	for _, f := range leakedKeyFindings(ctx, e, report.Configure(nil), run) {
		if f.Level == report.LevelFail {
			keys = append(keys, f)
		} else {
			run.Notes = append(run.Notes, f.Title+" "+f.Detail)
		}
	}
	// Without a commit there is no change to judge. Keep a refused run
	// blocked and say why the packages could not be checked.
	for _, f := range vulnerablePackageFindings(ctx, e, report.Configure(nil), run) {
		if run.Commit == "" && f.NotChecked {
			run.Notes = append(run.Notes, f.Title+" "+f.Detail)
			continue
		}
		keys = append(keys, f)
	}
	if run.Commit == "" {
		return keys
	}
	return append(keys, cloudSetupFindings(ctx, e, report.Configure(nil), run, "HEAD")...)
}

// touchedFiles asks git which files the change touches. The names are compared
// with the ones git ls-files gives, so both are read as the bytes git stores.
//
// A submodule that moved can hold any file, and only its commit is in this list,
// so then every file counts as touched.
func touchedFiles(ctx context.Context, e *Env, head string) (credentials.Touched, error) {
	root := gitRoot(e.WorkDir)
	base, err := change.ResolveBase(ctx, root, e.Getenv)
	if err != nil {
		return nil, err
	}
	out, err := projectgit.Output(ctx, root, "diff", "--raw", "-z", "--no-renames",
		"--ignore-submodules=none", base+"..."+head, "--")
	if err != nil {
		return nil, fmt.Errorf("git could not compare %s with %s", head, change.ShortBranch(base))
	}
	return readTouched(string(out)), nil
}

// readTouched reads the answer of git diff --raw -z.
func readTouched(out string) credentials.Touched {
	// Each file is two fields: ":100644 100644 <old> <new> M", then its name.
	const submodule = "160000"
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	touched := map[string]bool{}
	moved := false
	for i := 0; i+1 < len(fields); i += 2 {
		modes := strings.Fields(fields[i])
		moved = moved || len(modes) < 2 || modes[0] == ":"+submodule || modes[1] == submodule
		touched[fields[i+1]] = true
	}
	return func(path string) bool { return moved || touched[path] }
}

// touchedSinceTarget is what a pull request changes, counted from the commit GitHub
// says it goes into. The name of the branch is not enough: a tag can be called
// origin/main, and git takes it first.
//
// Only into the default branch, as in nothingToCheck. The result stays with the
// commit, so a pull request into a branch that already holds the key could be
// pointed at main afterwards. The files are the ones on disk, because those are the
// ones that were searched.
func touchedSinceTarget(ctx context.Context, e *Env) (credentials.Touched, error) {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil {
		return nil, err
	}
	if pr == nil || pr.BaseRef == "" || pr.BaseRef != pr.DefaultBranch || !fullHash.MatchString(pr.BaseSHA) {
		return nil, errors.New("this is not a pull request into the default branch")
	}
	git := func(args ...string) (string, error) {
		out, err := projectgit.Output(ctx, gitRoot(e.WorkDir), args...)
		return string(out), err
	}
	own, err := git("rev-list", "--count", pr.BaseSHA+"..HEAD", "--")
	if err != nil || strings.TrimSpace(own) == "0" {
		return nil, errors.New("the pull request has no commit of its own here")
	}
	return touchedSince(ctx, e, pr.BaseSHA)
}

// touchedHere is what differs from the target branch in a checkout that no CI system
// made. In CI only the commit GitHub names is good enough.
func touchedHere(ctx context.Context, e *Env) (credentials.Touched, error) {
	if pr, err := ghevent.Read(e.Getenv); err != nil || pr != nil || env.InCI(e.Getenv) {
		return nil, errors.New("this is a run in CI")
	}
	base, err := change.ResolveBase(ctx, gitRoot(e.WorkDir), e.Getenv)
	if err != nil {
		return nil, err
	}
	// On the local branch itself with no copy of the server's here, a key committed a
	// minute ago would look old.
	if strings.HasPrefix(base, "refs/heads/") {
		own, err := projectgit.Output(ctx, gitRoot(e.WorkDir), "rev-list", "--count", base+"..HEAD", "--")
		if err != nil || strings.TrimSpace(string(own)) == "0" {
			return nil, errors.New("nothing here says what the change is")
		}
	}
	return touchedSince(ctx, e, base)
}

// touchedSince compares the files on disk with the one commit that base and HEAD
// both come from.
func touchedSince(ctx context.Context, e *Env, base string) (credentials.Touched, error) {
	git := func(args ...string) (string, error) {
		out, err := projectgit.Output(ctx, gitRoot(e.WorkDir), args...)
		return string(out), err
	}
	// More than one means that the branches were merged into each other, and by one of
	// them a file that the default branch has deleted since is not a change.
	from, err := git("merge-base", "--all", base, "HEAD")
	if err != nil || !fullHash.MatchString(strings.TrimSpace(from)) {
		return nil, errors.New("git found no single commit that both branches come from")
	}
	out, err := git("diff", "--raw", "-z", "--no-renames", "--ignore-submodules=none", strings.TrimSpace(from), "--")
	if err != nil {
		return nil, errors.New("git could not compare the files with the default branch")
	}
	return readTouched(out), nil
}

// stoppedExit is what af ci exits with when the environment did not start.
//
// A failure found in the files takes precedence because retrying startup
// cannot fix a leaked key or vulnerable dependency. The reason is still
// printed, the way the command line prints any error.
func stoppedExit(e *Env, upErr error, files []report.Finding) error {
	for _, f := range files {
		if f.Level != report.LevelFail {
			continue
		}
		printError(e, upErr)
		return silent(gateError(f))
	}
	return upErr
}
