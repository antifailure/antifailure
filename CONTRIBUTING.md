# Contributing to Antifailure

Start with [the repository map](AGENTS.md). Pick the closest of ten common jobs in [TASKS.md](TASKS.md).
Each gives you a result to aim for, files to edit and tests to run from the repository root.

## How to tell when a change works

1. Before editing, describe one action and what the person should see. Check the
   current behavior against that expectation. If they differ, save a failing example.
2. Run the example after the change. Try a case that already worked, too.
   For instructions, follow them from scratch without relying on private notes.
3. Write steps that a new contributor can repeat from the pull request alone.
   Include the command, what actually happened and anything you couldn't verify.
   A check that never ran is not a pass.

Lead with the effect, not the name of the code. For example, instead of
“Fixed gap classification,” write “When the database check can't connect,
the report says it couldn't check the database. It doesn't say the database passed.”
Keep exact error codes and commands alongside the explanation so readers can search for them.

Reviewers: could you tell what changed and repeat the example without asking
the author? If not, ask for the missing step or result before approving.

## How a change ships

1. Push to `main`, or merge a pull request into it.
2. The required GitHub check is called `blocking lane`. Run `just gate` before pushing.
3. Unless publishing is paused, that commit becomes `build-<id>`, the latest release, and the hosted service deploys it.
4. To pin a build, set `AF_VERSION=build-<id>`. To roll back, pin the previous id from `gh release list --exclude-pre-releases`.
5. To pause live publishing, add a line starting `hold:` with a reason to `.github/publish-hold.txt`. Remove that line to resume.

## The one command

```
just gate
```

Run `just gate` before pushing. It runs the checks below without starting
Docker, a browser or a desktop app. If a check fails, read the last few lines
in the terminal or open its full log in `.gate-reports/`.

```
just gate-full
```

`just gate-full` runs everything: the fast lane, and the slow lane that CI runs
nightly and on demand. Some of its gates need Docker, a database or a browser,
and the desktop tests drive real applications where they are allowed to. Run it
when you change something those gates cover, or let the nightly run do it.

GitHub runs `blocking lane` on every push and pull request. It requires:
the engine tests in shards, the same tests run by Antifailure itself, the engine static checks, the engine lint and gate
tests, the engine live checks, the
control plane, the runner, www, the check that no credentials are in the tree,
the check that commits are attributed to their author, the action, which must
run the way a customer's workflow runs it, and the product's own Dogfood run.
Dogfood runs on pull requests and on main. On a pull request, six kinds of finding
about the interface are in its comment and in the Antifailure check, and do not turn
the CI run red until they give the same answer every time.
`tools/dogfood/only-findings.sh` names them. Everything else turns it red.

What runs nightly, in the slow lane, on a schedule and on a manual dispatch: the
engine fuzzing, the edition boundary, the enterprise module (Go, web and license
fuzzing), the reproducible build, the documents and site gates, the agent replay.
Windows tests, cross platform lint and CodeQL also run on a schedule in their own
workflows.

When the nightly run goes red on main, one GitHub issue titled "Nightly CI is red
on main" names the failing gates and the commits since the last green night. The
next green slow-lane run on main closes it with a comment that names that run.
A red night that arrives while the issue is open is added to it as a comment, so
there is only ever one.

`tools/gatecheck` compares local checks with the GitHub workflows for pull
requests. It also checks that `just gate-full` includes everything in
`just gate`. The build fails if the lists disagree.

**When a gate you did not touch goes red, check a clean copy of `main` before
you look at your own diff.** Three people arrived at this independently in one
evening and one of them lost two hours to it. A branch that has been open for a
while is being tested against its merge with `main`, so a failure can belong to
somebody else's commit entirely, and it will still be printed underneath your
change.

```
git worktree add /tmp/main-check origin/main && cd /tmp/main-check && just gate
```

The same move catches the opposite mistake, which is a gate that passes for you
and fails everywhere else. Your machine is not clean: it has the directory a
tool created, the image docker already pulled, the binary you built. All three
have produced a green local run and a red CI run here. `git clone --depth 1
file://$PWD /tmp/fresh` is a clean machine for the length of one command.

## Getting set up

```
git clone https://github.com/antifailure/antifailure
cd antifailure
just hooks     # turns on the commit hooks; see below
just setup     # checks your toolchain and names what is missing
just db        # starts the Postgres the control plane suites need
just stores    # starts the object storage the golden store suites need
just build     # builds the af binary into bin/af
just test      # unit and property tests
```

`just` itself is the only thing you need before `just setup` can help you:
`brew install just`, or see https://just.systems. `just` with no argument
lists every recipe.

`just hooks` is worth the ten seconds. It refuses a commit authored by an address that is known to belong to somebody
else's GitHub account, which is a mistake this repository has actually made.
CI checks it too, so the hook only decides whether you find out before the push
or after it.

You need Go 1.26, Node 24 or newer, npm, and a working Docker daemon. The
documentation gates need two more: `vale` for prose style and `lychee` for
links, both `brew install`.
`just setup` reports anything missing with the command that installs it, and
it also checks the two things about your clone that CI enforces: that the
hooks are on and that your commit identity is set.

If you only want to run Antifailure, check your machine with `af doctor`.

## The license of what you contribute

There is no CLA and no sign-off to add. You keep your copyright, and your
contribution is accepted under this repository's license: MIT everywhere except
`ee/`, which is under the Antifailure Enterprise License.

## Where process notes go

A commit here carries, when it needs them, the three process trailers
described below. No `Co-Authored-By`, no `Generated-with`, no
session identifier, and no link back to whatever tool was open at the time, in
the commit message or in the pull request description.

The reason is not modesty. A commit message here exists to explain the failure
the change fixes, to somebody reading `git log` in two years, and a trailer
naming a tool run is neither part of that explanation nor true for long: the
session it points at is gone and the link outlives it. The history of this
repository is public and permanent, and the remedy for a trailer that reached
`main` is rewriting `main`, which breaks every clone.

`just attribution` is the check, it runs in `just gate` and on every pull
request, and it reads three surfaces: the message of every commit your branch
adds, the pull request's own description, and the body of the squash commit
`just merge` is about to write. It names which rule it matched and quotes the
line, so a refusal says what to delete.

Process notes never go in the body. The body is published on the changelog page,
so a sentence about who typed the change, who reviewed it, which tool was rate
limited or how many tests passed does not belong in it. Put those facts in
trailers at the very end of the message: `Written-by: Haiku`,
`Verified-by: Sonnet` and `Notes: reviewed by hand, one line fixed`. The page
drops the whole trailer block by its structure, and nothing refuses a commit
for leaving them out.

Turn off automatic assistant footers. The two common forms, a
`Co-Authored-By:` trailer and a `Generated with ...` line, are both refused, and
so is the bare session URL that arrives with no key in front of it.

## Sharing tasks

Agents in one clone and its Git worktrees share a local task list. It lives
in Git's common directory, not in a commit. For separate clones on the same
machine, pass the same `--db /absolute/path/to/tasks.sqlite` before each
command. Use a private local directory outside the checkout. Share only with
people you trust: names identify owners but are not passwords.

```sh
python3 tools/tasks.py add orders-1 "Check the receipt total"
python3 tools/tasks.py list
python3 tools/tasks.py claim orders-1 ana
python3 tools/tasks.py update orders-1 ana blocked "Waiting for a sample receipt"
python3 tools/tasks.py list --since 2
python3 tools/tasks.py update orders-1 ana done "Receipt matches the order"
```

Only one claim wins. Use a different name for each agent. Use `working`
to post progress or `open` to hand the task back with a note. The next
owner sees that note. Keep each field to one line of at most 240 characters.
Save the largest `rev` from a list and pass it to `list --since` next time
to read only changed tasks. Each task appears once, with its latest note.

### Sync a local file

This does not contact Axis. If you have tasks from Axis, first put them
in this local JSON format, keeping the same ID each time:

```json
[{"id":"orders-1","title":"Check the receipt total"}]
```

Run `python3 tools/tasks.py sync tasks.json` with the path to that file.
New tasks default to open. To edit existing tasks, save the output of
`python3 tools/tasks.py list` to a private JSON file outside the repo.
Edit the title, status, owner or note, keep the ID and revision, then
sync the file back to **the same database**. A revision only has meaning
there. A blocked or done task needs a note. Open tasks have an empty owner.

Sync prints only the tasks it changed. Repeating the same edits does nothing.
Missing tasks and omitted fields stay as they were. A stale edit, duplicate
ID or invalid entry stops the whole import. Read the latest list and apply
your edits there. Never put secrets or customer data in a task.

## Branches and pull requests

Branch names are `area/short-description`, for example `masking/fpe-tweak` or
`docs/neon-provider`. Open one pull request per logical change.

The pull request template asks for four things and CI checks that they are
filled in:

1. What changed.
2. Which failure paths are covered, named by test.
3. Security considerations, or an explicit "none, and here is why".
4. Evidence: pasted command output, not a paraphrase.

### Read the diff, not the message

Review the whole diff of a pull request, including the files the message does
not mention. Automated checks can't tell whether the description matches the code.

`ff893073` is the case. Its subject and its entire message are about a Postgres
test port. It also removed 317 lines across twelve unrelated files: a runbook
step, four Terraform resources, a role assignment, a comment explaining a
failure, and a resource group from a document that counts them. Nine pull
requests were needed to put it back, eight days later, and every one of them
started with a person reading the diff.

The reason no consistency check sees this class is that it was a COHERENT
revert. It moved every side of every coupling at once: the runbook step and the
module comment that justified it, the step numbering and every reference to it,
the count of resource groups and the group being counted. Internal consistency
is exactly what a clean revert preserves, so a gate that compares two artifacts
against each other stays green over it by construction. That is not a gap
somebody can close with a better cross reference check, and building one is
time spent on a check that cannot fire.

The two shapes that ARE detectable are both useless as gates here. A commit
touching many files fires on every honest refactor, and a commit touching code
and documentation together fires on the correct habit this guide asks for. A
gate muted for noise reads as coverage while catching nothing, which is worse
than no gate.

So this one is a review practice and it stays one. If the message accounts for
part of the diff, ask about the rest before approving.

### Merging

Merge with `just merge <number>` and not with `gh pr merge` by hand.

```
gh pr view 231 --json body --jq .body > /tmp/merge-231.md
just merge 231 -body-file /tmp/merge-231.md -dry-run  # check everything and merge nothing
just merge 231 -body-file /tmp/merge-231.md
just merge 231 -check-fields  # ask the API whether its field names still exist
just merge 231 -confirm-only  # prove a merge landed, and name its commit
```

GitHub merges whatever branch protection lets through and says nothing about
what landed. `just merge` checks first and reads back afterwards:

* it requires all twelve of main's required contexts to report the literal word
  `success` on the pull request's exact head sha, and confirms that list
  against GitHub's branch protection rules;
* it reads `mergeStateStatus` and never `mergeable`, which only says whether
  the branch conflicts;
* one of the twelve is Antifailure's own run on the change, `dogfood / dogfood,
  against the control plane`. It takes about 35 minutes. When it says that it
  could not tell, the change does not merge;
* it says which red checks it is ignoring, because `Antifailure` and `dogfood /
  dogfood, our own test suites` are not required and reading a red mark on
  either as a block has cost this project hours;
* it always passes the squash body it was given, so nothing writes one nobody
  chose, and it refuses an attribution trailer in it. It also refuses an empty
  body when the pull request has a text, because the changelog is made from the
  commit and would show only the headline;
* it never passes `--delete-branch`, which deletes the branch even when the
  merge is refused and so closes the pull request. It prints the deletion
  command for you to run afterwards;
* and it reads the commit back off the remote afterwards, so a merge that was
  accepted and never landed is not reported as done. `-confirm-only` runs that
  one check on its own against any merged pull request.

The list of required checks is in two places: in GitHub's branch protection and
in `tools/prmerge/main.go`. When they differ, `just merge` refuses every merge.
So a new required check goes in with a pull request that changes the list, and
protection is changed in the minute before that pull request is merged, from its
own worktree.

When a required check stops everybody and cannot be repaired soon, take it out
of protection, and out of the list with the next pull request:

```
gh api repos/antifailure/antifailure/branches/main/protection/required_status_checks > before.json
jq --arg name "<the check>" '{strict, checks: [.checks[] | select(.context != $name)]}' before.json > after.json
gh api -X PATCH repos/antifailure/antifailure/branches/main/protection/required_status_checks --input after.json
```

Until that pull request is merged, `just merge` runs from its worktree.

The first version of this command asked `gh pr view` for a field called
`merged`. There is no such field, and all 25 of its tests passed anyway,
because every one of them answered from a fixture the suite itself had written.
The first real invocation died on its first call. So `-check-fields` reads the
other side of the boundary: it runs the same argument lists the merge path
runs, against a real pull request, and reports a name the API does not have or
a key a real response does not carry. It runs on every pull request in
`.github/workflows/ci.yml` as "the merge command still fits the API", and it
names what it could not check.

## The changelog

The changelog at https://antifailure.dev/changelog is generated from commit
messages. Every commit that lands on main is an entry: its subject line is the
headline and its body is the detail. So write the subject as what changed for
someone using the product, and write the body to explain it.

Nothing needs adding to `.changes/`, no release type, and no trailer. Entries
from before this change were fragments under `.changes/`. That directory is a
frozen archive, and nobody adds to it.

## Writing tests

Tests are not optional and they are not decorative. The rule we hold ourselves
to: every behavior has a test that would fail if the behavior broke, and every
failure path listed in a design note has a test that exercises it.

* Unit tests live next to the code.
* Pure transformations get property tests (`pgregory.net/rapid` in Go,
  `fast-check` in TypeScript).
* Every parser gets a fuzz target.
* Every provider implementation runs the shared conformance suite. A provider
  that skips a behavior must skip it explicitly, naming the missing capability.
* No real clock, no real randomness, no real network, no sleeps. Time comes
  from an injected `clock.Clock`.
* `engine/internal/testutil/fakes` holds doubles for the two provider
  interfaces, and each comes with fault injection. `fakes.Break` and
  `fakes.BreakRuntime` take something that works and return something that
  violates exactly one guarantee, so you can point a suite at it and find out
  whether the suite could have failed. That matters more than the doubles
  themselves: a suite nobody has watched go red is a list of assertions that
  might all be vacuous, and assertions go vacuous quietly.
  It covers `provider.Database` and `provider.Runtime`. Time is NOT here: the
  project already has `clock.Fake` in `engine/internal/clock`, which implements
  the real `clock.Clock` interface, and a second clock in this package would be
  one that cannot be injected where the code expects one. It does not
  yet cover the object store, the control plane client or the secret sources,
  and this sentence will be wrong the moment somebody adds one, so add it here
  too.

Tests run with the race detector in CI, always. A test that fails once in
twenty runs is a bug in the test or the code, not noise, so re-running until
green is not a fix; find the ordering that broke it.

One local caveat that is not flakiness: several tests assert a wall clock
budget, and those measure the machine as much as the code. On a loaded machine
they fail while nothing is wrong. `just gate` says so when the load average is
above one and a half times the core count, and the remedy is to re-run the
failure on its own before believing it.

### Adding a journey check

Use `runTree` in `engine/internal/cli` to decide which work the current
copy needs. Put the evidence that can change the next action in a typed
result. Make the decision before dispatch, including a reason that names
the observation. Use `RunPlannedChecks` for the whole batch so every
command uses the same selection and redaction setup. Preserve declared
order for ordinary commands.

To move an existing test without changing the engine, follow
[Move a test and repeat a failure](docs/src/content/docs/guides/cli-or-library.md#move-a-test-and-repeat-a-failure).
For a check that offers several actions, see
`examples/stack-journeys/adapter.py`. Assign stable numbered slots to
project actions. A branch that cannot inspect a required result returns
`blocked`. Test both orders of independent events and remove one source of
evidence to check that another branch still runs. From the repository root
run `go test ./engine/internal/check ./engine/internal/cli -run Journey`.
The CLI or library guide explains how to repeat the example on fresh copies.

## Writing a provider

Providers are the main extension point and they are meant to be written by
people outside this repository. Start at
`docs/src/content/docs/contributing/provider-authoring.md`. The short version:

```go
import "github.com/antifailure/antifailure/engine/conformance"

func TestMyProvider(t *testing.T) {
    conformance.RunDatabase(t, func(t *testing.T) provider.Database {
        return myprovider.New(...)
    }, conformance.Options{})
}
```

The suite tells you exactly what conformant means; its README is generated
from the subtest names, so it can never drift from what actually runs.

## Style

Format Go code with `gofmt` and `goimports`. Run `just lint` to check the
rules in `.golangci.yml`. For example, `unused` catches code that looks
complete but nothing calls. Check that new features actually run, too.
TypeScript uses `strict`. Watch for unnecessary uses of `any` in review.

Run `just prosecheck` to catch unfamiliar terms in the repository map,
this guide and the pull request template. Prose in
comments, docs, commit messages, and user-facing strings does not use em dashes
or double hyphens as punctuation. Error messages are written in the second
person, name the thing that failed, and say what to do next.

`tools/prosecheck` is the gate for that rule, and it does not reach everywhere
the rule applies, so it is worth knowing what is actually holding you. It reads
Markdown under `docs`, `examples`, `.changes`, `www`, `console` and the
repository root, and every file with a `ts`, `tsx` or `mjs` extension under
`www`, `console` and `docs`. It does not read Go, SQL, Terraform, YAML, or the
api's and runner's TypeScript. A defect in a Go comment or a Terraform comment
is yours to catch, and the engine carries four `require.NotContains` assertions
of its own because nothing else checks the strings the CLI prints.

We limit the punctuation check to those folders because `--` is the SQL line
comment and the POSIX end of options marker, so outside prose it is syntax far
more often than punctuation: of the 1242 lines outside the gate that match the
rule, 1120 are SQL comments. An em dash collides with no language here, which
is why the two halves of one rule do not reach equally far. The measurement and
the reasoning are in `tools/prosecheck/main.go`.

Every user-facing error carries a code from
`engine/internal/errors/catalog.yaml`. Adding a code without a catalog entry
fails the build, and so does a catalog entry that nothing returns.

## Proposals and decisions

Two documents, for two different moments.

An **RFC** in `docs/rfc/` comes first, using `docs/rfc/0000-template.md`. It is
for a change somebody outside this repository will notice: a new or changed
public interface, a manifest key, an event type, a guarantee. Open it as a
pull request with the RFC alone, so the design is argued before the code
exists and nobody has to weigh a proposal against the work already spent on
it. An RFC that turns out to be uncontroversial is cheap; it is one page.

An **ADR** in `docs/adr/` comes after, using `docs/adr/0000-template.md`. It
records what was decided and why, including the alternatives that lost. A
change to a public interface needs one whether or not it needed an RFC, because
the next person to read the interface needs the reason and the pull request
discussion will not be where they look.

Keep both to one page. A proposal nobody finishes reading is not a proposal.

## Security

Do not open a public issue for a security problem. `SECURITY.md` has the
address and our response targets.

Never commit a secret, a real customer record, or a screenshot containing
either. Test fixtures use synthetic data from seeded generators. Fake
credentials carry the `AF_FAKE_` prefix so scanners can tell them apart from
real ones, and the fakes refuse to start with a value that lacks it.

## Getting help

Open a discussion for a question, an issue for a bug, and an RFC pull request
for a design. We would rather answer a question early than review a large
change built on a wrong assumption.
