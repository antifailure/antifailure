package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/credentials"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/manifest"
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
func leakedKeyFindings(ctx context.Context, e *Env, gate report.Policy, run *report.Run, branch string) []report.Finding {
	fam := credentials.New(e.WorkDir, credentials.Options{
		Note:        func(note string) { run.Notes = append(run.Notes, note) },
		Touched:     func(ctx context.Context) (credentials.Touched, error) { return touchedFiles(ctx, e, branch) },
		SinceTarget: func(ctx context.Context) (credentials.Touched, error) { return touchedSinceTarget(ctx, e) },
	})
	reg := security.NewRegistry()
	reg.Register(fam)
	found, err := fam.Probe(ctx, security.Input{Policy: resolveSecurityPolicy(gate, reg), Clock: e.Clock})
	if err != nil {
		run.Notes = append(run.Notes, "the search for leaked keys did not finish: "+err.Error())
	}
	return found
}

// refusedRun is a run that ends before anything starts, with the keys the files
// hold in its report. Without a key it exits as any skipped run does.
func refusedRun(ctx context.Context, e *Env, run report.Run, branch, output, jsonOutput string) error {
	run.Findings = keysWithoutPolicy(ctx, e, &run, branch)
	if err := skippedRun(e, run, output, jsonOutput); err != nil {
		return err
	}
	return ciExit(run)
}

// nothingCheckedRun is a change that no check reads, which is searched for keys
// all the same: in the prose it changes, and in every file it does not.
//
// The levels are the project's own. A project that raised one has asked for it on
// every change, and nothingToCheck has already refused a manifest that does not
// load, so without one there is none and the defaults hold.
func nothingCheckedRun(ctx context.Context, e *Env, run report.Run, branch, output, jsonOutput string) error {
	gate := report.Configure(nil)
	if path, err := manifest.Find(e.WorkDir); err == nil {
		m, err := manifest.Load(path)
		if err != nil {
			return err
		}
		gate = report.Configure(m.Policy)
	}
	run.Findings = leakedKeyFindings(ctx, e, gate, &run, branch)
	writeReport(e, run, output, jsonOutput)
	return ciExit(run)
}

// unusableManifest is a run whose manifest cannot be used. It exits with what is
// wrong with the manifest, or with the key when there is one.
func unusableManifest(
	ctx context.Context, e *Env, cause error, branch, docsBase, output, jsonOutput string,
) error {
	run := report.Run{
		Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase,
		Skipped: "It could not be set up from antifailure.yaml: " + e.Redactor.String(validationDetail(cause)),
	}
	run.Findings = keysWithoutPolicy(ctx, e, &run, branch)
	writeReport(e, run, output, jsonOutput)
	return stoppedExit(e, cause, run.Findings)
}

// keysWithoutPolicy looks for keys on a run that has no policy to go by. The
// only one there is sits in the files being checked, and on a fork those are a
// stranger's, so the levels are the defaults.
//
// Only a key is a finding here. Anything less is a note, because a warning would
// give the run a result, and it has none: nothing ran.
func keysWithoutPolicy(ctx context.Context, e *Env, run *report.Run, branch string) []report.Finding {
	var keys []report.Finding
	for _, f := range leakedKeyFindings(ctx, e, report.Configure(nil), run, branch) {
		if f.Level == report.LevelFail {
			keys = append(keys, f)
		} else {
			run.Notes = append(run.Notes, f.Title+" "+f.Detail)
		}
	}
	return keys
}

// touchedFiles asks git which files the change touches. The names are compared
// with the ones git ls-files gives, so both are read as the bytes git stores.
//
// A submodule that moved can hold any file, and only its commit is in this list,
// so then every file counts as touched.
func touchedFiles(ctx context.Context, e *Env, branch string) (credentials.Touched, error) {
	root := gitRoot(e.WorkDir)
	base, err := change.ResolveBase(ctx, root, e.Getenv)
	if err != nil {
		return nil, err
	}
	if branch == "" {
		branch = "HEAD"
	}
	out, err := exec.CommandContext(ctx, "git", "-C", root, "diff", "--raw", "-z", "--no-renames",
		"--ignore-submodules=none", base+"..."+branch, "--").Output()
	if err != nil {
		return nil, fmt.Errorf("git could not compare %s with %s", branch, base)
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
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", gitRoot(e.WorkDir)}, args...)...).Output()
		return string(out), err
	}
	own, err := git("rev-list", "--count", pr.BaseSHA+"..HEAD", "--")
	if err != nil || strings.TrimSpace(own) == "0" {
		return nil, errors.New("the pull request has no commit of its own here")
	}
	// More than one means that the branches were merged into each other, and by one of
	// them a file that the default branch has deleted since is not a change.
	from, err := git("merge-base", "--all", pr.BaseSHA, "HEAD")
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
// That exits with the reason it did not start, unless a leaked key was found.
// A script reads the environment's code as a problem to retry, and a retry does
// not take a key out of a repository, so the key decides. The reason is still
// printed, the way the command line prints any error.
func stoppedExit(e *Env, upErr error, keys []report.Finding) error {
	for _, f := range keys {
		if f.Level != report.LevelFail {
			continue
		}
		if e.Out.Format == FormatJSON {
			_ = e.Out.JSON(ErrorDocument(upErr))
		} else {
			e.Out.Error(upErr)
		}
		return silent(gateError(f))
	}
	return upErr
}
