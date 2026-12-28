package env

import (
	"context"
	"os"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// baseNotFoundReason is what a pull request's checks that declare env are told
// when the base branch is not in the checkout. Without the base there is no
// manifest to compare the env names with, so those checks are not run on a guess.
const baseNotFoundReason = "the base branch could not be found in this checkout, so the check env names could not be compared with the base branch's antifailure.yaml; fetch the base branch (for example fetch-depth: 0)"

// baseUnreadableReason is the same refusal for a base manifest that does not
// parse. It is a different failure, so it has its own words.
const baseUnreadableReason = "the base branch's antifailure.yaml could not be read, so the check env names could not be compared with it; fix the base branch's antifailure.yaml first"

// baseSecretNames returns the environment variable names the base branch's
// manifest treats as secrets, and a reason when they cannot be established.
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
func (o *Orchestrator) baseSecretNames(ctx context.Context) ([]string, string) {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	inPullRequest := getenv("GITHUB_BASE_REF") != ""
	unresolved := func(reason string) ([]string, string) {
		if inPullRequest {
			return nil, reason
		}
		return nil, ""
	}

	ref, err := change.ResolveBase(ctx, o.opts.Root, getenv)
	if err != nil {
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
		listed, err := manifestListedAtRef(ctx, o.opts.Root, ref, prefix)
		if err != nil || listed {
			return unresolved(baseUnreadableReason)
		}
		// The ref exists and the tree does not list the manifest, so this change
		// adds it. The base never had secrets to protect.
		return nil, ""
	}
	m, err := manifest.Parse([]byte(text), rel, o.opts.Root)
	if err != nil {
		return unresolved(baseUnreadableReason)
	}
	return manifest.SecretEnvNames(m), ""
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

// manifestListedAtRef reports whether the manifest is an entry of the directory
// prefix at ref. It lists the tree, not the blob, so a manifest whose contents
// cannot be read is still seen as present. An error means git could not list
// the directory, which the caller treats as a base it could not read.
//
// Without --full-tree git looks for the folder dir is in once more inside of
// the directory it was given, and lists nothing.
func manifestListedAtRef(ctx context.Context, dir, ref, prefix string) (bool, error) {
	out, err := projectgit.Output(ctx, dir, "ls-tree", "--full-tree", "--name-only",
		ref+":"+strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line == manifest.FileName {
			return true, nil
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
