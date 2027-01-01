package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// baseNotFoundReason is what a pull request's checks that declare env are told
// when the base branch is not in the checkout. Without the base there is no
// manifest to compare the env names with, so those checks are not run on a guess.
const baseNotFoundReason = "the base branch could not be found in this checkout, so the check env names could not be compared with the base branch's antifailure.yaml; fetch the base branch (for example fetch-depth: 0)"

// baseUnreadableReason is the same refusal for a base manifest that does not
// parse. It is a different failure, so it has its own words.
//
// Both are written for GitHub, and baseReasonFor puts another system's setting in.
const baseUnreadableReason = "the base branch's antifailure.yaml could not be read, so the check env names could not be compared with it; fix the base branch's antifailure.yaml first"

// baseSecretNames returns the environment variable names the base branch's
// manifest treats as secrets, each with the file that says so, and a reason when
// they cannot be established.
//
// A pull request can edit antifailure.yaml so that a variable stops being a
// secret, and then list that variable in a check's env. The current manifest
// no longer names it, so only the base can say it was a secret. The base is
// the ref ResolveBase picks, and the manifest is read from that ref.
//
// Outside a pull request a missing base is not an error: a local run has no
// pull request to defend against, and the current manifest and the credential
// rules still apply. Inside one, a base that cannot be found or read gives a
// reason, which blocks every check that declares env.
//
// A name that another project of the base uses as a secret is refused too, because
// all checks of a job share one environment. The exception is a name that a check of
// this manifest already lists at the base: that was looked at when it was merged, and
// a pull request has to be able to go on running what runs today.
//
// A job for a branch is outside of one, also when the CI system says what the default
// branch is, and when a merge request is open for the branch.
func (o *Orchestrator) baseSecretNames(ctx context.Context, specs []check.Spec) (map[string]string, string) {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	job := codehost.Read(getenv)
	target := job.Base
	inPullRequest := getenv("GITHUB_BASE_REF") != "" || (target != "" && !job.BaseAssumed)
	unresolved := func(reason string) (map[string]string, string) {
		if inPullRequest {
			return nil, baseReasonFor(job, reason)
		}
		return nil, ""
	}

	ref, err := change.ResolveBase(ctx, o.opts.Root, getenv)
	if err != nil {
		return unresolved(baseNotFoundReason)
	}
	// ResolveBase goes on to the usual branches when this one is not in the
	// checkout, and another branch can lack what the pull request's own one has.
	if inPullRequest && ref != change.FullBranch("origin/"+target) && ref != change.FullBranch(target) {
		return unresolved(baseNotFoundReason)
	}
	prefix, err := gitShowPrefix(ctx, o.opts.Root)
	if err != nil {
		return unresolved(baseNotFoundReason)
	}

	// The manifest is read from the repository top, which is where git names a
	// file in a ref. A manifest in a subdirectory of the checkout has the
	// directory in front of its name.
	rel := prefix + manifest.FileName
	text, ok, _ := change.FileAtRef(ctx, o.opts.Root, ref, rel)
	if !ok {
		// FileAtRef reports absence and git failure the same way, so the tree is
		// asked directly. A manifest the tree lists but git cannot show is a base
		// that had one and could not be read, which blocks in a pull request.
		absent, err := absentAtRef(ctx, o.opts.Root, ref, rel)
		if err != nil || !absent {
			return unresolved(baseUnreadableReason)
		}
		// The base has nothing at that path. Either this change adds a project, or
		// it moved one, and the two look the same.
		names, err := everySecretAtRef(ctx, o.opts.Root, ref)
		if err != nil {
			return unresolved(unreadableReason(err))
		}
		return names, ""
	}
	secrets, err := manifest.ReadSecretEnvNames([]byte(text), rel)
	if err != nil {
		return unresolved(baseUnreadableReason)
	}
	listed, err := manifest.ReadCheckEnvNames([]byte(text), rel)
	if err != nil {
		return unresolved(baseUnreadableReason)
	}
	names := map[string]string{}
	if asksForMore(specs, listed) {
		others, err := everySecretAtRef(ctx, o.opts.Root, ref)
		if err != nil && inPullRequest {
			return nil, unreadableReason(err)
		}
		// Outside a pull request the others may stay unknown. This project's own
		// secrets are known, and they are refused below either way.
		if err == nil {
			names = others
		}
		for _, name := range listed {
			delete(names, name)
		}
	}
	for _, name := range secrets {
		names[name] = rel
	}
	return names, ""
}

// unreadableManifest is a manifest of the base that cannot say what it uses as a
// secret. Its text is what the blocked checks are told.
type unreadableManifest struct{ file, why, cure string }

func (u unreadableManifest) Error() string {
	return fmt.Sprintf("%s on the base branch %s, so the check env names could not be compared with it; %s", u.file, u.why, u.cure)
}

// unreadableReason names the file when one file is the cause.
func unreadableReason(err error) string {
	var u unreadableManifest
	if errors.As(err, &u) {
		return u.Error()
	}
	return baseUnreadableReason
}

// asksForMore reports whether a check lists a name in env that is not in listed.
func asksForMore(specs []check.Spec, listed []string) bool {
	for _, s := range specs {
		for _, name := range s.Env {
			if !slices.Contains(listed, name) {
				return true
			}
		}
	}
	return false
}

// everySecretAtRef returns the names that any manifest in the tree of ref treats
// as secrets, each with the first file that says so. An error means git could not
// list the tree or show a manifest in it.
//
// Every check of a job gets its values from the one environment that af runs in, so a
// name that is a secret for one project is that same secret for a project beside it.
//
// A manifest that cannot be decoded is left out, because one broken example would
// block every new project. Only the bytes at ref decide that, and not the files of
// the change, so the change cannot break one to hide a name. One that is a link is an
// error: its text is the name of another file.
//
// The files of a submodule are in another repository and are not looked at. To refuse
// every new project beside a submodule would stop many that have nothing to hide.
func everySecretAtRef(ctx context.Context, dir, ref string) (map[string]string, error) {
	out, err := projectgit.Output(ctx, dir, "ls-tree", "-r", "-z", "--full-tree", ref)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, entry := range strings.Split(string(out), "\x00") {
		about, file, _ := strings.Cut(entry, "\t")
		if !strings.HasSuffix("/"+file, "/"+manifest.FileName) {
			continue
		}
		text, ok, _ := change.FileAtRef(ctx, dir, ref, file)
		if strings.HasPrefix(about, "120000 ") {
			return nil, unreadableManifest{file, "is a link", "put the file itself there on the base branch first"}
		}
		if !ok {
			return nil, unreadableManifest{file, "could not be read", "fetch the base branch again (for example fetch-depth: 0)"}
		}
		secrets, err := manifest.ReadSecretEnvNames([]byte(text), file)
		if err != nil {
			continue
		}
		for _, name := range secrets {
			if names[name] == "" {
				names[name] = file
			}
		}
	}
	return names, nil
}

// baseReasonFor names the setting of the CI system that ran the job, because a
// GitLab job with GitHub's fetch-depth in its error sends somebody looking for a
// key that does not exist there.
func baseReasonFor(job codehost.Job, reason string) string {
	if !job.Known() || job.System == codehost.GitHubActions {
		return reason
	}
	return strings.Replace(reason, "(for example fetch-depth: 0)", "with "+job.FullHistory(), 1)
}

// gitShowPrefix is the directory of the checkout root that dir sits in, with a
// trailing slash, or empty at the root. git prints it for rev-parse.
func gitShowPrefix(ctx context.Context, dir string) (string, error) {
	out, err := projectgit.Output(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// absentAtRef reports whether ref has nothing at name, which is named from the
// top of the repository. An error means git could not read the tree or one of the
// folders on the way, which the caller treats as a base it could not read.
//
// Every folder on the way is asked for, from the top. The first one that is not
// there makes name new. One that is a link or a submodule holds files that this
// tree does not list, so name is not known to be absent then.
//
// Without --full-tree git looks for name inside of the folder dir is in, and
// without :(literal) it reads some names as patterns.
func absentAtRef(ctx context.Context, dir, ref, name string) (bool, error) {
	parts := strings.Split(name, "/")
	for i := range parts {
		out, err := projectgit.Output(ctx, dir, "ls-tree", "--full-tree", ref, "--",
			":(literal)"+strings.Join(parts[:i+1], "/"))
		if err != nil {
			return false, err
		}
		if len(out) == 0 {
			return true, nil
		}
		if !strings.HasPrefix(string(out), "040000 ") {
			return false, nil
		}
	}
	return false, nil
}

// specsDeclareEnv reports whether any selected check names an environment
// variable. Only then is the base manifest read.
func specsDeclareEnv(specs []check.Spec) bool {
	for _, s := range specs {
		if len(s.Env) > 0 {
			return true
		}
	}
	return false
}
