---
title: GitHub
description: An environment per pull request, and the two ways to run it.
sidebar:
  order: 13
---

```yaml
github:
  mode: actions        # or app, or off
  comment: true
  fork_policy: label
  teardown_on: [close, merge, ttl]
```

`comment` and `fork_policy` are read and acted on by the engine. `mode` and
`teardown_on` are printed by `af explain` and read by nothing, which is not an
oversight and is worth knowing before you set one: see
[the manifest reference](/docs/reference/manifest#github) for what happens
instead, and why the hosted control plane cannot read your manifest.

## Two ways to run it

**Without a control plane.** Everything happens inside the workflow. No server,
nothing to host. `af ci` brings the environment up, runs the agents, writes the
report and tears down, and the workflow's last step posts that report as one
comment which it edits in place. The environment lives for the length of the
job.

**With one.** The workflow does exactly the same work, and then tells the
control plane what happened. The control plane publishes a **check run** the
repository can require, maintains the comment itself, and owns the parts a
workflow cannot do: stopping a run when the pull request closes, noticing a run
that never reported, and keeping the history.

Which one you get is decided by the `control-plane` address the workflow
passes, and the example passes the repository variable `AF_CONTROL_PLANE` with
the control plane's own address as its default: the hosted one in the file you
copy, and the address of whichever control plane's App opened the pull request
that added the file. So a repository connected to a control plane reports to it
with nothing set, and the check the App posts is answered by the run. Set the
variable to point the run at a self hosted control plane. A repository no
control plane knows is refused a credential and the workflow comments for
itself. There is no mode to configure and nothing to keep in step.

It is a **variable** on your repository rather than a secret, because it is an
address and not a credential, and it is read by your workflow rather than by the
control plane. Do not confuse it with `AF_CONTROL_PLANE_TOKEN`, which is one
word longer and a different thing entirely: an engine token, for `af` talking to
a control plane from a terminal. Nothing here needs one.

That last sentence is a claim about the code rather than a wish, and this is
what makes it true. A workflow talks to a control plane twice, and neither call
carries a stored credential:

- **The engine**, while the run is happening, reporting the events that say an
  environment is coming up, is ready, or has been torn down.
- **The report step**, at the end, publishing what the run concluded.

Both trade the same thing for a short-lived credential: the workflow identity
GitHub signs for a job with `id-token: write`. That is the one permission the
example workflow declares for this, and it is the whole of the setup. The
credentials each call gets back are scoped and expire on their own, so there is
nothing to rotate and nothing to leak, and a fork's pull request cannot obtain
either, because GitHub does not mint an identity for one.

If you set `AF_CONTROL_PLANE_TOKEN` anyway, the engine uses it and does not ask
for an identity. That is the path for a self-hosted engine that is not running
in GitHub Actions, and it stays supported.

## The reusable workflow and the action

The file in a customer's repository is about thirty lines, and the reason is
that it does almost nothing itself. Its one job calls a reusable workflow in
this repository, and that workflow calls the action:

```yaml
jobs:
  check:
    uses: antifailure/antifailure/.github/workflows/check.yml@v1
    secrets: inherit
    with:
      dispatch: ${{ toJSON(inputs) }}
      control-plane: ${{ vars.AF_CONTROL_PLANE || 'https://app.antifailure.dev' }}
```

**`.github/workflows/check.yml`** is the reusable workflow. It runs on the
caller's event with the caller's `github` context, so the fork label gate and
the concurrency group read the caller's pull request, which is where they
belong. It checks out with `fetch-depth: 0`, because `af change` diffs against
the merge base, runs `af change` once to learn which variables the manifest
reads, and then calls the action with exactly those secrets, each looked up by
name. It exists as a workflow rather than only as an action because of that
last part: a composite action cannot read a caller's secrets, and
`secrets: inherit` is only available to a reusable workflow.

**`action.yml`** is the action, `antifailure/antifailure@v1`. It installs `af`,
installs the agent runner when the command needs a browser, works out what the
change touches, runs the command, tells a control plane what happened when
there is one, and leaves the comment otherwise. Every input reaches a script
through `env:` rather than through an expression inside a `run:` block, so an
input carrying a quote cannot become a command.

The secret selection is the part worth understanding. `af change` writes the
variables the manifest names, `database.source_url_env` among them, to its step
outputs as `secrets`. The reusable workflow looks each one up in the caller's
secrets by that name, twelve slots at most, and hands the action name and value
pairs under `env:`. The action exports each pair under its name. Nothing else
in the caller's secret store is read, which is what code scanning requires and
what a first version of the workflow got wrong by passing `toJSON(secrets)`.
Anything the caller already set through `env:` is left alone. A repository
whose manifest names `PRODUCTION_DATABASE_URL` therefore needs a secret of that
name and nothing in its workflow file mentions it.

**`v1`** is a moving tag. Each time a build becomes the newest one, the tag moves
to that build's commit, so a customer's file names the major version once and
follows the newest build without a line to change. The `version` input pins the
`af` binary the action installs,
and is separate from the tag: the tag chooses the workflow and the action, the
input chooses the engine. Both inputs, every output, and the case for calling
the action directly are on [the action reference](/docs/reference/action).

## The check

One check run per commit, named **Antifailure**, so a branch protection rule can
require it. The name is stable on purpose: changing it would silently
un-require the check on every repository that named it.

It is not the workflow's job. That one appears on the same pull request as
**check / Antifailure rehearsal**, and it is green when the job exited zero,
which `af ci` does on a run that verified nothing. The check named Antifailure
is the verdict, and it concludes when the run reports. Require the verdict.
The two carried the same name once, and a first pull request showed a green
Antifailure beside an amber Antifailure with nothing to say which to believe.

| The check says | GitHub's conclusion | Merges behind a required check? |
| --- | --- | --- |
| Every check passed | `success` | yes |
| Passed, with something your policy accepts | `success` | yes |
| A check failed | `failure` | no |
| Blocked before anything could be checked | `action_required` | no |
| Nothing was verified | `action_required` | no |
| Nothing failed, but some checks have no answer | `action_required` | no |
| One workflow comes and goes | `action_required` | no |
| Nothing was verified: the run never reported back | `timed_out` | no |
| Superseded by a newer commit | `cancelled` | no |
| Waiting for a runner / Building the environment | not concluded | not yet |

**Blocked and nothing-was-verified are not passes.** The temptation is GitHub's
`neutral`, which reads as "nothing to say", and `neutral` PASSES a required
check. A pull request whose agents never ran would then merge behind a green
tick, which is the failure this product exists to make impossible: `af test`
exits zero on `unverified`, so a green job means the job exited, not that
anything was checked.

GitHub's conclusion vocabulary is smaller than ours, so two of ours share
`action_required`. They stay apart in the check's title, which is the first line
anybody reads, and in the comment.

The check is never greener than the first line of the report. When the report
says "Could not tell if this is ready to merge", the check is not green, with one
exception. `policy.unevaluated` set to `warn` or `ignore` says that you accept a
check that could not start or an invariant that could not be asked. If nothing
else is missing, the check is then green, and its title says that your policy
accepts something. The same title is used when a check failed and
`policy.check_failed` accepts that.

## Which of your workflow runs is the check

A GitHub App is delivered a `workflow_run` event for **every** workflow in your
repository, not only the one that runs Antifailure. A repository with one
workflow never notices. A repository with seventeen does, and this one did: a
lint job that finishes green in fifty seconds looks, from the outside, exactly
like the check finishing without reporting, and the check on this repository's
own pull requests read "Nothing was verified" for its entire life because a
security scan kept crossing the line first.

So a workflow run has no standing here until it says which run it is, and it
says so by asking for a callback credential:

```
POST /v1/pr/callback-token
Authorization: Bearer <the workflow identity GitHub signed>
{"head_sha": "<the commit>"}
```

The `run_id` inside that identity is GitHub's own claim about the job, not
something the workflow asserts, so no job can introduce itself as another one.
From then on that run is the check: its completion decides the verdict when it
did not report, and its end is how we know that the environment is gone.

**Ask for it before the work, not beside the report.** The example workflow does
this in its second step, and the three things it buys are all lost by asking at
the end:

- the check reads "Building the environment and running the agents" for the
  minutes that is true, rather than "Waiting for a runner" while one is working;
- a job that dies halfway is a run this control plane can name, so it knows when
  the environment behind it is gone;
- a run that dies is reported in seconds rather than at the deadline.

A commit where no run ever introduces itself is not passed and not failed.
When the repository's own Antifailure workflow finishes on the pull request
without having claimed the commit, the check concludes then: "Nothing was
verified", with a sentence naming `AF_CONTROL_PLANE`, this control plane's
address and this page, because the run reported somewhere else or nowhere.
When no run claims the commit within 45 minutes, the check asks GitHub. While a
run of the pull request is unfinished, the check stays open and says how long that
run has been open: a busy queue is not the fault of your change. When every run has
ended, or after a day, it reads "Nothing was verified: the run never reported back", which is
`timed_out` and true: nothing came back at all. A skipped or cancelled run of
the workflow concludes nothing, because a label that is not the approval label
skips the job by design and a push cancels the run it supersedes.

## One comment, about one commit

The comment's first line carries the commit it is about. That is not decoration:
somebody pushes while a check is running, the first run is cancelled, the
cancellation finishes after the second run started, and without the fence the
comment ends up reporting a commit that is no longer the head with nothing to
say so. A result that is stale in a way the reader cannot detect is worse than
no result.

So a run whose commit is no longer the head updates its own check, which is
correct because that check belongs to that commit, and does not touch the
comment.

## A fork never reaches a secret

A pull request from a fork runs code somebody outside your organisation wrote.
Two independent things keep it away from your credentials, and neither is
sufficient alone.

GitHub withholds your repository's secrets and the workflow identity token from
a pull request job running on a fork. That is GitHub's rule and it needs nothing
from you.

And the control plane issues no callback credential for a fork's commit until a
maintainer adds the `antifailure:allow` label. **The approval is for that exact
commit.** The next push withdraws it, because a maintainer approved code they
read and the next push is code nobody read. The check on an unapproved fork
commit says so, with the label to add.

**What the approval does and does not buy, said plainly.** GitHub's own rule is
that a `pull_request` job on a fork gets a read-only token, no secrets, and
therefore no workflow identity to exchange, so a fork's own job cannot report a
result to a control plane whatever anybody grants it. The label is what makes
the control plane willing to ACCEPT a result for that commit; the result still
has to come from a run that can prove itself, which means a maintainer starting
one from the console or from the Actions tab against the base repository.

Without a control plane there is nothing for the job to report to, so none of
this arises: the workflow runs on the fork's pull request, `af ci` does its
work, and the comment step posts the report with the `pull-requests: write` the
job already has. The fork still gets no secrets, which is GitHub's doing and not
this product's.

That GitHub rule is documented rather than observed here. Establishing it would
mean opening a fork pull request against this repository, which is a public
action nobody has approved, so it is stated as GitHub's documented behaviour and
not as something this project has watched happen.

## Forks

```yaml
  fork_policy: label     # never, label, or always
```

The section above is what GitHub and the control plane do on their own. This is
the part your manifest decides, and it is enforced by the engine on the machine
running the job.

`label` is the default and the right one: nothing runs until a maintainer adds
the `antifailure:allow` label, which is a person deciding. `never` refuses forks
whatever anybody labels. `always` runs everything, and is only reasonable for a
repository where every contributor already has write access.

### An approval is for one commit

The label approves the commit that is on the pull request when you add it. A
later push, or closing and reopening the pull request, needs a new approval,
because the label may then be older than the code: remove the label and add it
again. The check says so when that is what it waits for. Look at the newest
commit just before you add the label, since a push a moment earlier is part of
what you approve.

### What an approved run can reach

With GitHub's defaults, a `pull_request` run from a fork has a read only token,
none of your secrets and no workflow identity, on a machine GitHub throws away.
Three setups give it more:

- **A self-hosted runner.** The code can reach whatever that machine can: its
  Docker daemon, its network, and files that earlier jobs left behind. Use a
  machine that is thrown away after each job, or keep forks on GitHub's.
- **A private repository that sends secrets or write tokens to forks.** Both are
  settings under Actions. The code then has them, and that includes the address
  of your production database if it is a secret.
- **`pull_request_target`.** The run has the base repository's secrets and token.

**Read the fork's workflow files before you approve its run in GitHub.** On
`pull_request`, GitHub uses the workflow files in the pull request, so a fork can
change the machine a job runs on or remove this check. The label cannot stop
that. GitHub's own approval of a fork's run can: under Settings, Actions,
require it for all external contributors.

### Where it is enforced

`af ci`, `af up`, `af test` and `af load run` all refuse, before an environment
is named and before the Docker daemon is touched. The refusal is `AF-GH-003`,
and `af ci` also writes a report saying the check did not run.

What the check shows depends on the policy:

| Policy | A fork without the label | `af ci` exits |
| --- | --- | --- |
| `label` | Red until a maintainer adds `antifailure:allow` | `9`, nothing was verified |
| `never` | Green, and **nothing was tested** | `0` |
| `always` | Checked like any other pull request | the result of the check |

A pull request event whose payload cannot be read is red under every policy,
because nobody can tell whose code it is.

**`never` does not protect you from a fork's pull request.** It keeps the fork's
code off your runner and it leaves the job green, because no label could ever
turn a red one green. If this job is the check your branch requires, a fork's
pull request can be merged untested. Use `label` if a fork must be checked
before it is merged. With a control plane, the `Antifailure` check it posts
stays blocked until a maintainer approves that exact commit with the label,
whatever this setting says.

It applies to `pull_request` and to `pull_request_target`. The second one
matters most: it hands the base repository's secrets to a job checking out a
stranger's code, on purpose, which is exactly the configuration this exists for.

This is the gate that works on a self-hosted runner, where GitHub's own rule
buys you nothing: the Docker daemon, the registry login and the network are
already on the machine, and self-hosted is the ordinary shape here because an
environment needs a daemon and a golden.

### On another CI system

The policy also applies on GitLab CI, Bitbucket Pipelines, Azure Pipelines and
Jenkins. They do not all tell a job the same about forks:

| System | What the job is told | What counts as a fork |
| --- | --- | --- |
| GitLab CI | A merge request pipeline names the project the code comes from | Another project than the one the merge request goes to, or none named |
| Bitbucket Pipelines | Nothing. Bitbucket starts no pipeline for a pull request from a fork | Nothing, because no such job runs |
| Azure Pipelines | A pull request run says whether it is from a fork | A run that says yes or says nothing. A run that somebody starts by hand for `refs/pull/<number>/merge` says nothing |
| Jenkins | A multibranch project names the fork in `CHANGE_FORK`, when its branch source reports one | A pull request with `CHANGE_FORK`. One without it counts as your own |

On Jenkins, two things are yours to set up:

- **Look at whether your branch source reports forks.** Open a pull request from a
  fork and print `CHANGE_FORK` in the job. If it is empty, remove the behaviour that
  discovers pull requests from forks from the branch source, or set `CHANGE_FORK`
  to the name of the fork yourself.
- **Do not build forks in a job that is not part of a multibranch project.** Such a
  job has no `CHANGE_ID`, so Antifailure sees no pull request there and the policy
  does not apply.

The label cannot approve a pull request there, because none of these systems tells
a job which commit the label was given to. With `label`, the check stays red. To
have the code checked, look at it and push its commits to a branch of your own
repository.

The policy is read from the target branch that the job fetched from the repository
the pull request goes to. When that branch is not in the checkout, the policy is
`label`. It is also `label` when a GitLab pipeline runs in the fork's project, because
`origin` is the fork there.

On Jenkins, Antifailure compares the address of `origin` with the address of the pull
request. When it cannot tell that both are the same repository, the policy is `label`
too. That is always so for Azure Repos, and for a GitLab that is served below a path
and cloned over ssh.

### The policy is read from the base branch

Your manifest is in your repository, so on a fork pull request the checked out
`antifailure.yaml` is the fork's copy. Reading the policy from there would let
anybody add `fork_policy: always` to their own pull request and walk through the
gate, so the policy is read from the base branch instead, which is the only copy
a contributor cannot edit.

Two consequences worth knowing before they surprise you. Changing the policy
takes effect when the change lands on the base branch, not when it is proposed.
And a checkout that does not carry the base commit cannot be read, so the gate
falls back to `label` and says so in the report; the workflow template checks out
with `fetch-depth: 0`, which is also what `af change` needs.

### The workflow has to be woken by the label

Adding a label is an event, and a workflow that does not subscribe to it will
not run again when a maintainer approves. The template lists it:

```yaml
on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review, labeled, unlabeled]
```

Without `labeled`, no approval can work, because only that event says which commit
was approved.

A label the check does not know changes nothing. The job runs for a few seconds
under the name `Antifailure, label ignored`, and the last result stays. It is not
skipped, because GitHub counts a skipped job as a success.

The control plane's own gate in front of this one is not configurable: it
applies `label` behaviour to every repository, because it never reads your
manifest, so it cannot honour `never` or `always`.

## Sending events with no token at all

A workflow that reports to a control plane needs a credential, and the obvious
one is wrong. A repository secret holding an engine token is readable by every
workflow in the repository, has to be created by a person before anything works,
and never expires, so it is the single thing most likely to still be valid a
year after whoever pasted it has left.

So the job proves who it is instead. GitHub Actions can mint a short lived
OpenID Connect token for a job, signed by GitHub, and the control plane
exchanges it for an engine token that expires in fifteen minutes.

```yaml
permissions:
  id-token: write        # without this GitHub mints nothing
  contents: read
```

```bash
# The identity, from the runner. ACTIONS_ID_TOKEN_REQUEST_* are set by the
# runner only when id-token: write is granted.
identity=$(curl -sS -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
  "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=antifailure-control-plane" | jq -r .value)

# The exchange.
curl -sS -X POST "$AF_CONTROL_PLANE/v1/auth/github-oidc" \
  -H 'content-type: application/json' \
  -d "{\"token\": \"$identity\"}"
# {"token": "aft_...", "expires_at": "...", "org_id": "...", "repository": "owner/name"}
```

The audience is `antifailure-control-plane` and it is not optional. GitHub's
default audience is your organisation's URL, which every workflow of every
repository in the organisation gets by asking for nothing, so a token minted for
something else entirely would be a valid credential here. Naming an audience
makes the token useless anywhere else and makes a token minted elsewhere useless
here.

### The claim, which usually makes itself

Access to an organization comes from a claim on the repository, not from the
token. Most customers never make one by hand: when a repository has no claim and
exactly one organization has the Antifailure GitHub App installed on its owner,
the claim is created on the first exchange and recorded as having come from the
installation.

**Why a claim exists at all**, because this is the part that looks like
friction and is not. A GitHub identity token says, truthfully and with a
signature nobody can fake, "this job runs in repository R". It says nothing
about who R belongs to. Anybody with a GitHub account can create a repository,
put `id-token: write` in a workflow, and mint a genuine, correctly signed token
naming it. A control plane that read that claim and looked up "the organisation
for that repository's owner" would have verified a stranger's signature
perfectly and then let them write into whichever tenant the lookup landed on.

So the claim is what grants and the token only identifies. What the installation
changes is who makes the claim, not whether one is needed: an installation is
GitHub telling this control plane you control the account, checked against a
signature when it was delivered, which is the same evidence a manual claim is
measured against with one step fewer.

**What is refused** is a repository with no claim AND no installation to stand
in for one, with `"reason": "no_binding"`. A repository whose owner nobody has
installed the App on reaches nobody. So does one whose owner two organisations
have installed on, because choosing between them would decide which tenant your
events land in by the order rows come back, and that is refused rather than
guessed at.

One repository can be claimed by one organisation. A second claim is refused
with `"reason": "already_claimed"`.

**Claiming by hand** is for a repository the App is not installed on, or one you
want claimed before its first run. An owner or admin does it once:

```bash
curl -sS -X POST "$AF_CONTROL_PLANE/v1/oidc/bindings" \
  -H "authorization: Bearer $AF_CONTROL_PLANE_TOKEN" \
  -H 'content-type: application/json' \
  -d '{"repository": "your-org/your-repo"}'
```

Revoking a claim stops new exchanges **and kills the credentials that claim
already issued**, which is what makes it a revocation rather than a note:

```bash
curl -sS -X DELETE "$AF_CONTROL_PLANE/v1/oidc/bindings/your-org/your-repo" \
  -H "authorization: Bearer $AF_CONTROL_PLANE_TOKEN"
# {"revoked": true, "repository": "your-org/your-repo", "tokensRevoked": 1}
```

A fork gets none of this. GitHub does not grant `id-token: write` to a pull
request job running on a fork, so there is no identity to exchange, and the fork
case is closed by GitHub's own rules rather than by this control plane
remembering to check.

## Teardown, and what "torn down" means

An environment that outlives its pull request is the leak this product exists to
prevent, so teardown is asked for when the pull request closes or merges, when a
newer commit supersedes the run, and when a check times out.

**This control plane never cancels a workflow run.** GitHub can cancel a whole
run and not one job of it, so a cancel would also end your tests, your build or a
deploy. `af ci` tears the environment down on every exit, so the control plane
waits for that: it looks every five minutes, for at most a day, until the engine
says the environment is gone or GitHub says the run ended. The published workflow
stops its own old job when you push again, through its concurrency group. When a
pull request closes, a job that is running ends by itself.

The console reports the state it is actually in, and none of them is a guess:

| Teardown | What it means |
| --- | --- |
| nothing to remove | no environment was ever reported for this commit |
| asked for | recorded, and waiting for the job to end |
| in progress | it is being looked at right now |
| done | the runtime confirmed it. The environment is gone |
| gave up | there was no route to it. Says so, and names `af down` |

That last row is the honest one. An environment with no live workflow run behind
it is one nothing here can reach, and reporting it torn down would be the same
lie the console used to tell: the button set a column and nothing anywhere read
it, so the page said the environment was gone while the containers kept running.

**`teardown_on` is accepted and read by nothing.** Teardown happens whatever you
put there, and there is no combination of its three values that turns it off. In
a workflow `af ci` tears down before it writes the report, including on a failed
job and including on a cancelled one, and the runner goes away at the end of the
job regardless. The `ttl` outcome is real and is configured somewhere else: the
ceiling on how long an environment may live is
[`runtime.max_ttl`](/docs/reference/manifest), and that one is read. `af explain`
says so against the setting, so the manifest and the command agree.

## What the App must be granted

[Standing up production](/docs/self-hosting/production#9-create-the-production-github-app)
carries the permission and event lists, with what each one is for and why the
rest are refused. It is one list rather than two so that they cannot drift.

The one worth knowing here: the console's controls need **Actions: write**, and
declaring it on the App is not the same as holding it. Widening an existing
App's permissions asks every installation to accept the new grant and changes
nothing until somebody does, so the App's settings page can read Actions: write
while every installation of it still refuses a dispatch.

GitHub does not name the state it refuses in, so the console works it out and
says which of these it is:

| What GitHub answers | What it can mean |
| --- | --- |
| `403 Resource not accessible by integration` | The installation holds no Actions write, **or** the App was never given that repository. |
| `404 Not Found` | There is no workflow file of that name on the default branch, **or** no repository of that name this App can see. |
| `422` | The branch does not exist, the workflow declares no `workflow_dispatch` trigger, or it does not declare the inputs the console sends. |

A missing permission is checked before the workflow file is looked for, so a
403 hides whether the file is even there: granting the permission can reveal a
second thing to fix.

## The pull request the App opens

Installing the App on a repository that has no workflow file is enough to get
one. The control plane records a setup row for each repository an installation
covers, and a sweeper works through them: it looks for
`.github/workflows/antifailure.yml` on the default branch, and when the file is
there the row is marked present and nothing else happens. When it is not, the
sweeper creates a branch called `antifailure/setup` from the default branch,
writes the file there, and opens a pull request titled **Check every pull
request with Antifailure**. An existing branch of that name is reused rather
than refused.

The pull request's body says what will happen once it is merged, that nothing
runs until then, what the fork policy does, the optional secrets by name, and
the one repository variable the hosted control plane needs. The webhook that
records the installation makes no GitHub call itself; the sweeper does the
work, so a burst of installations cannot time out a webhook delivery.

Writing a file needs **Contents: Read and write** on the App. An installation
that granted only read cannot have a branch created for it, and the row is
marked as needing permission with the remedy in one sentence, rather than
retried until it fails. Widening an existing App's permission asks every
installation to accept the new grant, which
[Standing up production](/docs/self-hosting/production#9-create-the-production-github-app)
walks through. Five failed attempts of any other kind mark the row failed with
the last error kept.

The console shows every state. The environments page and the empty
organization shell carry a "Getting connected" list with one line per
repository, its state, and a link to the pull request when there is one, so an
installation that is waiting on a merge or a permission is visible rather than
silently absent.

## Reusing image layers between runs

Every run builds each service image from its Dockerfile. A run that changes one
line still rebuilds everything below that line, unless the earlier layers come
from a cache. Three environment variables tell `af up` and `af ci` to read and
write one. When none of them is set, nothing changes.

| Variable | What it does |
| --- | --- |
| `AF_BUILDX_BUILDER` | The name of a Buildx builder that uses the `docker-container` driver. A cache needs it. |
| `AF_BUILD_CACHE_FROM` | Cache entries to read from. Separate several entries with a semicolon. |
| `AF_BUILD_CACHE_TO` | Cache entries to write to. Separate several entries with a semicolon. |

Each entry is a Buildx cache spec, such as `type=local,src=/path/to/cache` or
`type=registry,ref=ghcr.io/your-org/cache`. Every entry needs a `type=`. An
empty entry between two semicolons is refused, and so is a cache with no
builder. Both fail at once with [AF-BLD-014](/docs/reference/errors), before
any build starts.

**The builder must be a `docker-container` builder.** The default builder cannot
write a cache. Create one on the machine that runs the build:

```sh
docker buildx create --name af-cache --driver docker-container
```

A spec with no `scope` or `ref` is shared by every service in the run. That is
what you want. BuildKit keys each layer by its content, so two services that
share a base image reuse the same layers, and nothing gets mixed up.

One caution: services build several at a time, and every build writes to the
same cache location, so the entry the last build to finish writes is the one
kept. The cache pays off most for a manifest with one service, or with services
that share most of their layers.

On GitHub Actions, keep the cache directory between runs with `actions/cache`,
and read it and write a fresh copy on each run. Write to a new directory, then
swap it in only when the run produced one. `mode=max` adds to the cache on every
write, so without the swap it grows without bound.

End the cache key with the run id. `actions/cache` saves only when the exact key
was not found, so a key made of the Dockerfile alone is saved once and never
again: every layer that changed since then is rebuilt on every run. With the run
id in the key each run saves what it built, and `restore-keys` restores the
newest entry for the same Dockerfile, then the newest of any. Each entry is as
large as the cache directory, and GitHub removes the least recently used
entries first.

```yaml
- uses: docker/setup-buildx-action@v4
  with:
    name: af-cache
    driver: docker-container
- uses: actions/cache@v5
  with:
    path: ${{ runner.temp }}/af-build-cache
    key: af-build-${{ runner.os }}-${{ hashFiles('Dockerfile') }}-${{ github.run_id }}
    restore-keys: |
      af-build-${{ runner.os }}-${{ hashFiles('Dockerfile') }}-
      af-build-${{ runner.os }}-
- name: Build with the cache
  env:
    AF_BUILDX_BUILDER: af-cache
    AF_BUILD_CACHE_FROM: type=local,src=${{ runner.temp }}/af-build-cache
    AF_BUILD_CACHE_TO: type=local,dest=${{ runner.temp }}/af-build-cache-new,mode=max
  run: af up
- name: Keep the build cache
  if: always()
  run: |
    if [ -d "$RUNNER_TEMP/af-build-cache-new" ]; then
      rm -rf "$RUNNER_TEMP/af-build-cache"
      mv "$RUNNER_TEMP/af-build-cache-new" "$RUNNER_TEMP/af-build-cache"
    fi
```

A registry works the same way, and needs no `actions/cache` step. Log in to the
registry first, then point both variables at it:

```yaml
- name: Build with a registry cache
  env:
    AF_BUILDX_BUILDER: af-cache
    AF_BUILD_CACHE_FROM: type=registry,ref=ghcr.io/your-org/af-cache
    AF_BUILD_CACHE_TO: type=registry,ref=ghcr.io/your-org/af-cache,mode=max
  run: af up
```

A cache that cannot be used never fails a build. If Buildx cannot start, or the
registry refuses the cache, the build runs again without it and the output says
`the build cache could not be used, building without it`. A real Dockerfile
error still fails the build, and it is never retried.

A first run with an empty cache builds everything, exactly as it did before the
variables existed. The only extra work is writing the cache at the end.

## Starting a run from the console

The console's **Create environment**, **Run agents**, **Run load**, **Run
workload** and **Tear down** controls do not run anything on the control plane.
They dispatch a run of your own workflow, in your own repository, on the branch
the environment is on. Your database, your secrets and your captured traffic
stay where they already are.

That needs two things. The App has Actions write, above. And the workflow
accepts a dispatch:

```yaml
on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review, labeled, unlabeled]
  workflow_dispatch:
    inputs:
      command: { type: choice, default: up, options: [up, down, agents, load, scenario, explore], description: "Which part to run" }
      workflows: { description: "Comma separated names out of the manifest. Empty means all of them." }
      duration: { description: "How long to send load for, as a Go duration such as 60s" }
      scale: { description: "Multiplier on production's rate" }
      seed: { description: "Makes two runs do the same thing" }
      concurrency: { description: "Ceiling on requests in flight" }
      run_id: { description: "Leave it empty. The engine asks." }
```

Almost always a permission the App was not granted, or a token from a workflow
with a narrower `permissions:` block than the job needs. The message carries
GitHub's own words, which name the missing scope.

Related: [scheduling](/docs/concepts/scheduling), [the control plane](/docs/self-hosting/control-plane).
