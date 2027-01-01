package cli

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The fork gate: where `github.fork_policy` stops being a printed word.
//
// The claim in the schema is "a fork's code would otherwise run with the
// environment's credentials", and the claim in the pull request guide is
// "nothing runs until a maintainer adds the label, which is a person
// deciding". Neither was true. ForkPolicy was normalised, validated and
// printed by `af explain`, and no code path anywhere read it, so
// `fork_policy: never` refused nothing and the label was a string in two
// descriptions.
//
// What customers actually had was GitHub's own default, which withholds
// secrets from a fork's `pull_request` job on a GitHub-hosted runner. That is
// real and it is not this. It does nothing on a self-hosted runner, where the
// Docker daemon, the registry login and the network are ambient on the
// machine, and it does nothing under `pull_request_target`, which hands the
// base repository's secrets to a job checking out a stranger's code on
// purpose. Self-hosted is the ordinary shape for this product, because an
// environment needs a daemon and a golden.
//
// THE TRAP THIS AVOIDS, and it is the whole reason the gate is not three
// lines: the manifest is IN the repository, so on a fork pull request the
// checked out `antifailure.yaml` is the FORK'S manifest. Reading the policy
// out of the tree under test would let anyone defeat the control by adding
// `fork_policy: always` to their own pull request, which is a security control
// that is not one. The policy is therefore read from the BASE branch, which is
// the only copy the fork cannot edit, and the base commit is taken from a ref
// GitHub wrote rather than from anything in the checkout.
//
// It fails closed. Every state where fork-ness or the policy cannot be
// established lands on `label`, which needs a person, rather than on "carry
// on". The one exception is a run that is not a pull request at all: a push, a
// dispatch and a workstation have no fork in the question and the policy is
// silent for them.

// forkDecision is what the gate concluded, plus how it got there.
type forkDecision struct {
	ghevent.Decision
	// Policy is the policy that was applied.
	Policy schema.ForkPolicy
	// Source says where the policy was read from, for the report. A gate that
	// silently used a different file than the reader is looking at is a gate
	// nobody can debug.
	Source string
	// Notes are what could not be established, said out loud. A fallback that
	// happens quietly is a fallback nobody knows they are relying on.
	Notes []string
	// Relabel says that the label is there and does not count for this commit, so
	// the way forward is to add it again.
	Relabel bool
	// NoLabel says that no label can approve on this CI system. Reason then says
	// what a maintainer does instead.
	NoLabel bool
}

// forkGate decides whether this process may bring an environment up.
//
// It reads the manifest itself rather than taking one, because it has to run
// before the orchestrator is built. Building an orchestrator resolves
// providers, reaches the Docker daemon and names an environment, and a
// refusal that happens after all of that is a refusal that already did some of
// what it was refusing.
//
// A job can carry the variables of GitHub's event and those of another system, for
// one when the first starts the second. Then both are asked, and either can refuse.
func forkGate(e *Env) forkDecision {
	d := forkGateGitHub(e)
	job := codehost.Read(e.Getenv)
	if d.Refused || !job.Known() || job.System == codehost.GitHubActions {
		return d
	}
	if other := forkGateElsewhere(e, job); other.Refused || d.Policy == "" {
		return other
	}
	return d
}

// forkGateGitHub is the decision by the event that GitHub started the run for.
func forkGateGitHub(e *Env) forkDecision {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil {
		// A pull request event whose payload could not be read. This is the
		// state where an early version of this function would have been
		// worthless: folding it into "not a pull request" makes every
		// unreadable payload an allow, and the payload is the only thing that
		// says whether the code is a stranger's.
		return forkDecision{
			Decision: ghevent.Decision{Refused: true, Reason: fmt.Sprintf(
				"This is a %s event and the payload could not be read (%v), so whether the code "+
					"comes from a fork could not be established. Nothing runs on an answer nobody has.",
				e.Getenv("GITHUB_EVENT_NAME"), err)},
			Policy: schema.ForkLabel,
			Source: "not read",
		}
	}
	if pr == nil || !pr.FromFork() {
		return forkDecision{}
	}

	policy, source, notes := baseForkPolicy(e, pr.BaseSHA)
	d := forkDecision{
		Decision: ghevent.Decide(policy, pr),
		Policy:   policy, Source: source, Notes: notes,
	}
	if !d.Refused && policy == schema.ForkLabel && !checkedOut(e, pr.HeadSHA) {
		d.Decision = ghevent.Decision{Refused: true, Reason: fmt.Sprintf(
			"The approval is for commit %.12s, and that is not the code checked out here.", pr.HeadSHA)}
	}
	d.Relabel = d.Refused && policy != schema.ForkNever && pr.Labelled()
	return d
}

// checkedOut reports whether the code in this checkout is the head of the pull
// request the event names: that commit itself, or the merge GitHub made of it.
//
// A workflow that checks out a branch by name gets whatever was pushed last,
// which need not be what the event is about. The merge counts only when it is the
// commit GitHub started this run for, because anybody can push a merge of their
// own whose second parent is that head.
func checkedOut(e *Env, sha string) bool {
	out, err := projectgit.Output(context.Background(), e.WorkDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || sha == "" {
		return false
	}
	head := strings.TrimSpace(string(out))
	if head == sha {
		return true
	}
	if e.Getenv("GITHUB_EVENT_NAME") != "pull_request" || head != e.Getenv("GITHUB_SHA") {
		return false
	}
	// The commit object, and not rev-list: a checkout one commit deep hides the
	// parents from rev-list and still has them in the object.
	body, err := projectgit.Output(context.Background(), e.WorkDir, "cat-file", "-p", "HEAD")
	if err != nil {
		return false
	}
	var parents []string
	for _, line := range strings.Split(string(body), "\n") {
		if line == "" {
			break
		}
		if p, ok := strings.CutPrefix(line, "parent "); ok {
			parents = append(parents, p)
		}
	}
	return len(parents) == 2 && parents[1] == sha
}

// forkGateElsewhere is the same decision for a job that GitHub Actions did not
// start. The CI system says in its variables whose code it is, and one that does
// not say leaves the pull request to be treated as a fork's.
func forkGateElsewhere(e *Env, job codehost.Job) forkDecision {
	if !job.MayBeFork() {
		return forkDecision{}
	}
	policy, source, notes := targetForkPolicy(e, job)
	reason := job.Refusal(policy)
	return forkDecision{
		Decision: ghevent.Decision{Refused: reason != "", Reason: reason},
		Policy:   policy, Source: source, Notes: notes, NoLabel: true,
	}
}

// targetForkPolicy reads the policy from the branch the pull request merges into,
// where the system names no commit of it. The branch is the one the checkout
// fetched from the repository, by its full name, because a tag can have the short
// one.
//
// Only a checkout of the repository that the pull request goes to has the owner's
// word. A pipeline can also run in the fork, where origin is the fork and everything
// on it is the fork's. Then the policy is the default, which waits for a person.
func targetForkPolicy(e *Env, job codehost.Job) (schema.ForkPolicy, string, []string) {
	if job.Base == "" {
		return unreadForkPolicy(string(job.System) + " did not name the base branch")
	}
	if !originIsTarget(e, job) {
		return unreadForkPolicy("this checkout is not of the repository that the " + job.Noun() + " goes to")
	}
	name := "the base branch " + job.Base
	return forkPolicyAt(e, change.FullBranch("origin/"+job.Base), name, job.FullHistory())
}

// originIsTarget reports whether origin is the repository the pull request goes to.
// Jenkins has no variable that says it, and some of its branch sources fetch a
// fork's code from the fork, so there the address of the remote is compared with the
// address of the pull request.
func originIsTarget(e *Env, job codehost.Job) bool {
	if job.System != codehost.Jenkins {
		return job.InTarget
	}
	out, err := projectgit.Output(context.Background(), e.WorkDir, "remote", "get-url", "origin")
	return err == nil && job.Repository != "" &&
		strings.EqualFold(remotePath(strings.TrimSpace(string(out)), job.Host), job.Repository)
}

// remotePath is the whole path of a repository in the address of a remote. The last
// two parts are not enough here, because evil/acme/shop ends like acme/shop.
func remotePath(remote string, host codehost.Host) string {
	path := ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		path = u.Path
	} else if _, after, ok := strings.Cut(remote, ":"); ok {
		path = after // git@host:owner/name.git
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	// Bitbucket Data Center serves its repositories over https below scm, which can
	// itself be below a folder of the server. On every other host scm is a name that
	// somebody can take, and then it belongs to the path.
	if host == codehost.BitbucketDataCenter {
		if _, after, ok := strings.Cut("/"+path, "/scm/"); ok {
			return after
		}
	}
	return path
}

func unreadForkPolicy(why string) (schema.ForkPolicy, string, []string) {
	return schema.ForkLabel, "the safe default",
		[]string{why + ", so the fork policy is the default, `label`"}
}

// baseForkPolicy reads github.fork_policy from the commit GitHub named as the base
// of the pull request, and from nowhere else.
//
// It used to try the base branch by name and then the first parent of HEAD. A
// fork can push a merge commit of its own and choose both parents, and a name can
// belong to something else in a checkout. The hash is in the event, which the
// runner writes and no pull request can edit.
//
// The returned policy is never empty: every failure lands on label, because
// label is the answer that asks a person and every other answer decides on
// their behalf with less information than they have.
func baseForkPolicy(e *Env, base string) (schema.ForkPolicy, string, []string) {
	if !fullHash.MatchString(base) {
		return unreadForkPolicy("the event names no base commit")
	}
	return forkPolicyAt(e, base, "the base commit "+base[:12], "`fetch-depth: 0`")
}

// forkPolicyAt reads the policy from the manifest of one revision. name is what a
// person is told that revision is, and history the setting of the CI system that
// brings it into the checkout.
func forkPolicyAt(e *Env, rev, name, history string) (schema.ForkPolicy, string, []string) {
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return schema.ForkLabel, "the safe default",
			[]string{"there is no antifailure.yaml here (" + err.Error() + "), so the fork policy is the default, `label`"}
	}
	root := repoRoot(path)
	// The manifest's name relative to the directory git runs in, spelled the
	// way git spells a path: forward slashes, and "./" so it is resolved from
	// that directory rather than from the top of the repository. Trimming the
	// root off the path by hand left "\antifailure.yaml" on Windows, which git
	// does not find, and without "./" a manifest in a subdirectory was looked
	// for at the top. Either way the base branch's policy went unread and the
	// gate fell back to label, so a base branch that said never or always was
	// not the one deciding.
	rel := "antifailure.yaml"
	if r, relErr := filepath.Rel(root, path); relErr == nil && r != "." {
		rel = filepath.ToSlash(r)
	}

	if _, err := projectgit.Output(context.Background(), root, "cat-file", "-e", rev+"^{commit}"); err != nil {
		// The usual cause is a shallow clone, which is why the workflow template
		// sets fetch-depth: 0.
		return unreadForkPolicy(name + " is not in this checkout, which " + history + " brings in")
	}
	body, err := projectgit.Output(context.Background(), root, "show", rev+":./"+rel)
	if err != nil {
		return unreadForkPolicy("there is no " + rel + " in " + name)
	}
	m, err := manifest.Parse(body, rev+":"+rel, root)
	if err != nil {
		// A base manifest this build cannot parse is not a licence to use the
		// fork's.
		return unreadForkPolicy("antifailure.yaml in " + name + " could not be read (" + err.Error() + ")")
	}
	if m.GitHub == nil {
		return schema.ForkLabel, name, nil
	}
	return m.GitHub.ForkPolicy, name, nil
}

// refuseFork turns a refusal into the error a command that has no report exits
// with.
func refuseFork(d forkDecision) error {
	detail := d.Reason
	for _, n := range d.Notes {
		detail += " (" + n + ")"
	}
	if d.Relabel {
		detail += " Remove the label and add it again to approve this commit."
	}
	return aferrors.Coded(aferrors.AFGH003, "detail", detail)
}

// forkRun is the report for a pull request the fork policy refused.
//
// A whole Run rather than a line on stderr, because the report is how this
// product speaks on a pull request and a refusal that only reaches the job log
// is a refusal a maintainer never sees. It carries the branch, the commit and
// the documentation base like any other run, so the comment that replaces the
// last one is the same shape as the one it replaces.
func forkRun(e *Env, branch, docsBase string, d forkDecision) report.Run {
	skipped := d.Reason
	switch {
	case d.Policy == schema.ForkNever:
		skipped += " Nothing in this pull request was tested. The check does not fail for that, " +
			"because this policy is the owner's choice for every fork."
	case d.NoLabel:
		// The reason says what a maintainer does. No label is part of it.
	case d.Relabel:
		skipped = fmt.Sprintf("To have this commit checked, a maintainer removes the `%s` label and adds it again. ",
			ghevent.ApprovalLabel) + skipped
	case d.Source != "not read":
		// First, because it is the one thing the reader can do. Not when the
		// event could not be read, where a label repairs nothing.
		skipped = fmt.Sprintf("To have this pull request checked, a maintainer adds the `%s` label. ",
			ghevent.ApprovalLabel) + skipped
	}
	if d.Source != "" && d.Source != "the safe default" && d.Source != "not read" {
		skipped += fmt.Sprintf(" The policy is `%s`, read from %s.", d.Policy, d.Source)
	} else {
		skipped += fmt.Sprintf(" The policy applied is `%s`.", d.Policy)
	}
	return report.Run{
		Branch: branchName(e, branch), Commit: commitSHA(e),
		DocsBase: docsBase, Skipped: skipped, Notes: d.Notes,
	}
}

// skippedRun writes the report for a run that did not happen, and returns the
// error for a run that could not judge the change.
//
// It used to return nil, on the argument that nothing was learned about the
// change, so there was nothing to fail it for. The first half is right and is
// the reason this is not a pass: a repository that requires this check would
// merge the pull request untested, and the sentence in the report stops nobody
// once the check is green. So it exits with AF-AGT-007, the code a run whose
// workflows all reached no verdict already has. That code is not the one a
// real failure has, so a gap on our side still does not read as broken code.
//
// The other half of the argument was that `fork_policy: never` would paint
// every fork's pull request red for good, which teaches a maintainer to stop
// reading the check. That one holds, because no label or push could ever turn
// it green, so never stays at zero. See forksAreNotChecked.
//
// A finding that fails wins over both. Whatever looked at the change before it
// was refused did learn something, and its own exit code says what.
//
// Both report files, not just the Markdown one. main's `--report-json` landed
// after this was written, and the workflow's publish step runs only when
// report.json exists. Writing the Markdown alone here would make a refused fork
// the one outcome a control plane never hears about, which is the outcome it
// most needs in order to say what label to add.
func skippedRun(e *Env, run report.Run, output, jsonOutput string) error {
	writeReport(e, run, output, jsonOutput)
	if run.Verdict() == report.VerdictFail {
		return ciExit(run)
	}
	if forksAreNotChecked(e) {
		return nil
	}
	return silent(aferrors.Coded(aferrors.AFAGT007, "detail", run.Skipped))
}

// forksAreNotChecked reports whether this run was refused because the owner
// chose `fork_policy: never`.
//
// It asks the gate rather than the report, so the zero this answer turns into
// rests on the same reading of the base branch as the refusal. Every state the
// gate could not establish comes back as label, and so never as this.
func forksAreNotChecked(e *Env) bool {
	fork := forkGate(e)
	return fork.Refused && fork.Policy == schema.ForkNever
}

// commentEnabled reports whether a comment should be left on the pull request.
//
// `github.comment` was the second of the four settings in that block that
// nothing read. It defaults to true, `af explain` printed "comment on", and
// `comment: false` left the comment exactly where it was, because writeReport
// wrote the file whatever the manifest said and the workflow's own step posted
// whatever it found.
//
// Scoped to a CI job on purpose. The setting is about a comment on a pull
// request, and on a workstation `af ci --report out.md` is somebody asking for a
// file with a flag, which is a different question that this must not answer.
// GITHUB_ACTIONS is the runner's own marker, so GitHub's other variables in a
// shell do not make it a job.
func commentEnabled(e *Env) bool {
	job := codehost.Read(e.Getenv)
	if !job.Known() || (job.System == codehost.GitHubActions && e.Getenv("GITHUB_ACTIONS") == "") {
		return true
	}
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return true
	}
	m, err := manifest.Load(path)
	if err != nil || m.GitHub == nil || m.GitHub.Comment == nil {
		return true
	}
	return *m.GitHub.Comment
}

// announceComment tells the workflow whether to leave a comment.
//
// A STEP OUTPUT rather than suppressing the report file, and the first version
// of this did suppress the file. `github-lifecycle` caught why that is wrong
// and the reason is concrete rather than stylistic: the hosted publish step
// builds its payload with `jq --rawfile markdown report.md` while being gated
// on `hashFiles('report.json')`, so a missing report.md does not skip that
// step, it makes it fail. `comment: false` would have turned a quiet run into
// a red one, which is the opposite of what somebody setting it asked for.
//
// The wider principle, which is why this is the better shape anyway:
// `comment: false` means DO NOT COMMENT, not DO NOT PRODUCE A REPORT. The
// report is consumed by the job summary, by the control plane and by anybody
// reading the artifact, and none of those is a comment. Deciding in the engine
// and gating in the workflow keeps the setting meaning what it says and leaves
// every consumer intact.
//
// The precedent is `af change`, which already writes its plan to GITHUB_OUTPUT
// at writeChangeOutputs, so a workflow step can read a decision the engine
// made. Written on every run including when it is true, for the same reason
// that function gives: a key that appears only when it is false reads as an
// empty string in a workflow expression, and an empty string is not `true` to
// somebody debugging at eleven at night.
func announceComment(e *Env) {
	path := e.Getenv("GITHUB_OUTPUT")
	if path == "" {
		return
	}
	value := "true"
	if !commentEnabled(e) {
		value = "false"
		e.Out.Printf("  no comment will be left, because antifailure.yaml sets github.comment: false\n")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644) //nolint:gosec // the runner chose this path
	if err != nil {
		// Said rather than swallowed. A workflow reading an output nobody
		// wrote sees an empty string, and the condition below treats anything
		// that is not "false" as a comment, so the failure is toward leaving
		// one. That is the safe direction and it is still worth reporting.
		e.Out.Printf("  could not write comment to GITHUB_OUTPUT: %v\n", err)
		return
	}
	defer func() { _ = f.Close() }()
	if _, wErr := f.WriteString("comment=" + value + "\n"); wErr != nil {
		e.Out.Printf("  could not write comment to GITHUB_OUTPUT: %v\n", wErr)
	}
}
