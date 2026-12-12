package main

import (
	"flag"
	"fmt"
	"io"
	"regexp"
)

// maxAttempts bounds how many times apply re-decides when the latest release
// keeps moving under it. Three is enough for two promotions to land at once,
// and a fourth change in a row is a signal to stop and look, not to keep
// racing.
const maxAttempts = 3

// Decision is the answer to "should this build become the latest release".
type Decision string

const (
	// DecisionPromote means the build is ahead of the current latest, or there
	// is no latest at all.
	DecisionPromote Decision = "PROMOTE"
	// DecisionAlreadyLive means the current latest was cut from this same
	// commit. Nothing needs publishing, but the moving tag is still set.
	DecisionAlreadyLive Decision = "ALREADY_LIVE"
	// DecisionSkipNewerLive means a newer build is already the latest. This
	// build stays published as a prerelease and is not promoted.
	DecisionSkipNewerLive Decision = "SKIP_NEWER_LIVE"
	// DecisionRefuseDiverged means the build and the latest are on different
	// branches of history. Main is linear, so this is a fault to look at.
	DecisionRefuseDiverged Decision = "REFUSE_DIVERGED"
	// DecisionRefuseUnknown means GitHub answered a comparison status this
	// command does not know. An unfamiliar answer is never read as a pass.
	DecisionRefuseUnknown Decision = "REFUSE_UNKNOWN"
)

// Latest is the release the latest pointer names, with the commit its tag
// points at. Two Latests are the same only when all three fields are.
type Latest struct {
	ReleaseID int64
	Tag       string
	SHA       string
}

// Decide maps the current latest and GitHub's comparison of the build against
// it to a decision. It makes no calls, so every row can be tested on its own.
// relation is the compare status, and it is ignored when there is no current
// latest.
func Decide(current *Latest, relation string) Decision {
	if current == nil {
		return DecisionPromote
	}
	switch relation {
	case "ahead":
		return DecisionPromote
	case "identical":
		return DecisionAlreadyLive
	case "behind":
		return DecisionSkipNewerLive
	case "diverged":
		return DecisionRefuseDiverged
	default:
		return DecisionRefuseUnknown
	}
}

// exitCode is the process result for a decision. Only a refusal to promote a
// diverged or unrecognised build is a failure. A skip is the normal outcome of
// two builds finishing in the wrong order, and it exits cleanly.
func exitCode(d Decision) int {
	switch d {
	case DecisionRefuseDiverged, DecisionRefuseUnknown:
		return 1
	default:
		return 0
	}
}

// reasonFor is the one line a person reads to learn why. It names the tag
// that is serving, because that is what the question is about.
func reasonFor(d Decision, current *Latest, relation string) string {
	switch d {
	case DecisionPromote:
		if current == nil {
			return "There is no latest release yet, so this build becomes the first one."
		}
		return fmt.Sprintf("This commit is ahead of the current latest, %s.", current.Tag)
	case DecisionAlreadyLive:
		return fmt.Sprintf("This commit is already the latest release, %s.", current.Tag)
	case DecisionSkipNewerLive:
		return fmt.Sprintf("A newer build, %s, is already the latest release. This build stays a prerelease.", current.Tag)
	case DecisionRefuseDiverged:
		return fmt.Sprintf("This commit and the current latest, %s, have diverged. Main is linear, so "+
			"nothing is promoted until someone works out why.", current.Tag)
	default:
		return fmt.Sprintf("GitHub compared the commits and answered %q, which this command does not "+
			"recognise, so nothing is promoted.", relation)
	}
}

// judge reads the current latest and asks GitHub how the build compares with
// it, then decides. A missing latest never calls the compare endpoint.
func judge(c *gh, sha string) (Decision, *Latest, string, error) {
	current, err := c.currentLatest()
	if err != nil {
		return "", nil, "", err
	}
	if current == nil {
		return Decide(nil, ""), nil, "", nil
	}
	relation, err := c.relation(current.SHA, sha)
	if err != nil {
		return "", nil, "", err
	}
	return Decide(current, relation), current, relation, nil
}

var (
	repoPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	fullSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	buildTagFormat = regexp.MustCompile(`^build-[0-9]{8}-[0-9]{6}-[0-9a-f]{7}$`)
	gitNamePattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// commonFlags are the flags every subcommand takes, so a missing repository or
// a malformed commit fails before any request is sent.
type commonFlags struct {
	repo string
	api  string
	sha  string
	tag  string
}

func registerCommon(fs *flag.FlagSet, c *commonFlags) {
	fs.StringVar(&c.repo, "repo", "", "the repository, as owner/name")
	fs.StringVar(&c.api, "api", "https://api.github.com", "the API root")
	fs.StringVar(&c.sha, "sha", "", "the full commit sha of the build")
	fs.StringVar(&c.tag, "tag", "", "the build tag, build-<id>")
}

func validateCommon(c commonFlags) error {
	if !repoPattern.MatchString(c.repo) {
		return fmt.Errorf("-repo must be owner/name, got %q", c.repo)
	}
	if !fullSHAPattern.MatchString(c.sha) {
		return fmt.Errorf("-sha must be a full 40 character lowercase commit sha")
	}
	if !buildTagFormat.MatchString(c.tag) {
		return fmt.Errorf("-tag must be build-<id>, got %q", c.tag)
	}
	return nil
}

func newClient(repo, api string) (*gh, error) {
	tok, err := token()
	if err != nil {
		return nil, err
	}
	return &gh{base: api, repo: repo, token: tok, http: defaultHTTP()}, nil
}

func decideCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("decide", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c commonFlags
	registerCommon(fs, &c)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := validateCommon(c); err != nil {
		_, _ = fmt.Fprintf(stderr, "promote decide: %v\n", err)
		return 2
	}
	client, err := newClient(c.repo, c.api)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote decide: %v\n", err)
		return 1
	}
	d, current, relation, err := judge(client, c.sha)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote decide: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "decision=%s\n%s\n", d, reasonFor(d, current, relation))
	return 0
}

// applyOptions is what apply needs beyond the common flags.
type applyOptions struct {
	channel string
	moveTag string
}

func applyCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c commonFlags
	registerCommon(fs, &c)
	var o applyOptions
	fs.StringVar(&o.channel, "channel", "", "test (report only) or live (promote)")
	fs.StringVar(&o.moveTag, "move-tag", "", "git tag to move to the promoted commit, for example v1")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := validateCommon(c); err != nil {
		_, _ = fmt.Fprintf(stderr, "promote apply: %v\n", err)
		return 2
	}
	if o.channel != "test" && o.channel != "live" {
		_, _ = fmt.Fprintf(stderr, "promote apply: -channel must be test or live, got %q\n", o.channel)
		return 2
	}
	if o.moveTag != "" && !gitNamePattern.MatchString(o.moveTag) {
		_, _ = fmt.Fprintf(stderr, "promote apply: -move-tag %q is not a plain tag name\n", o.moveTag)
		return 2
	}
	client, err := newClient(c.repo, c.api)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote apply: %v\n", err)
		return 1
	}
	return apply(client, c, o, stdout, stderr)
}

// apply is the decide, check and write loop. The writes happen only on the
// live channel, only on PROMOTE or ALREADY_LIVE, and only after the latest has
// been read twice with the same answer.
func apply(c *gh, f commonFlags, o applyOptions, stdout, stderr io.Writer) int {
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		d, current, relation, err := judge(c, f.sha)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "promote apply: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "decision=%s\n%s\n", d, reasonFor(d, current, relation))

		if o.channel == "test" {
			if d == DecisionPromote {
				_, _ = fmt.Fprintf(stdout, "would promote %s\n", f.tag)
			}
			return exitCode(d)
		}

		if d == DecisionAlreadyLive {
			return ensureMovedTag(c, f, o, stdout, stderr)
		}
		if d != DecisionPromote {
			return exitCode(d)
		}

		rel, err := c.releaseByTag(f.tag)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "promote apply: %v\n", err)
			return 1
		}
		if rel == nil {
			_, _ = fmt.Fprintf(stderr, "promote apply: no release is named %s. The build has to be published "+
				"before it can be promoted, and nothing was changed.\n", f.tag)
			return 1
		}
		if rel.Draft {
			_, _ = fmt.Fprintf(stderr, "promote apply: release %s is still a draft. Publish it first. "+
				"Nothing was changed.\n", f.tag)
			return 1
		}

		// The compare and set. The latest is read again, and if it moved while
		// the build was being judged, the whole decision is made again.
		again, err := c.currentLatest()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "promote apply: %v\n", err)
			return 1
		}
		if !sameLatest(current, again) {
			_, _ = fmt.Fprintf(stdout, "the latest moved from %s to %s while deciding, so deciding again\n",
				describe(current), describe(again))
			continue
		}

		if err := c.publish(rel.ID); err != nil {
			_, _ = fmt.Fprintf(stderr, "promote apply: making %s the latest: %v\n", f.tag, err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "promoted %s to latest (release %d)\n", f.tag, rel.ID)
		return moveTagOrReport(c, f, o, stdout, stderr)
	}
	_, _ = fmt.Fprintf(stderr, "promote apply: the latest release kept changing across %d tries. Nothing was "+
		"promoted by this run. Look at the releases page before trying again.\n", maxAttempts)
	return 1
}

// ensureMovedTag runs for ALREADY_LIVE. The build is already the latest, so the
// only thing that can be missing is the moving tag, and setting it again is a
// no-op when it is already right.
func ensureMovedTag(c *gh, f commonFlags, o applyOptions, stdout, stderr io.Writer) int {
	if o.moveTag == "" {
		_, _ = fmt.Fprintln(stdout, "nothing to write: the build is already the latest release")
		return 0
	}
	return moveTagOrReport(c, f, o, stdout, stderr)
}

func moveTagOrReport(c *gh, f commonFlags, o applyOptions, stdout, stderr io.Writer) int {
	if o.moveTag == "" {
		return 0
	}
	if err := c.moveTag(o.moveTag, f.sha); err != nil {
		_, _ = fmt.Fprintf(stderr, "promote apply: moving tag %s to %s: %v\n", o.moveTag, f.sha, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "tag %s now points at %s\n", o.moveTag, f.sha)
	return 0
}

func sameLatest(a, b *Latest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func describe(l *Latest) string {
	if l == nil {
		return "no latest release"
	}
	return l.Tag
}
