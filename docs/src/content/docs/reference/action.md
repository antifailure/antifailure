---
title: The GitHub Action
description: Every input and output of antifailure/antifailure@v1, and every input of the reusable workflow that calls it.
sidebar:
  order: 11
---

Two published surfaces run Antifailure inside GitHub Actions. The **action**,
`antifailure/antifailure@v1`, is `action.yml` at the root of the repository. It
installs `af`, works out what the change touches, runs the check, and leaves
the comment. The **reusable workflow**, `.github/workflows/check.yml`, is what
a customer's file calls: it checks out with full history, applies the fork
label gate and the concurrency group, and calls the action with the caller's
secrets. [An environment per pull request](/docs/getting-started/pull-requests)
is the page that gets you a check. This page is what the two files accept.

`v1` is a moving tag. Each time a build is promoted to newest, the tag moves to
that build's commit, so `@v1` always runs the newest build's action and reusable
workflow. To keep the engine on one build, set `version`.

## Inputs of the action

| Input | Default | What it does |
| --- | --- | --- |
| `version` | empty | The build of `af` to install, such as `build-20261212-153045-1a2b3c4`. The `build-` prefix is optional. Empty installs the newest build. A release from before builds existed, such as `v1.2.1`, also works. |
| `command` | `ci` | What to run. `ci` on a pull request. The hosted control plane sends `up`, `down`, `agents`, `load`, `scenario` or `explore` through `dispatch` instead, and that wins when both are set. |
| `dispatch` | `{}` | The caller's `workflow_dispatch` inputs as JSON, which is what `toJSON(inputs)` produces. Empty or `{}` means this is a pull request and the command is `ci`. |
| `control-plane` | empty | Address of a hosted control plane. Empty skips both calls to it, and the job comments for itself. |
| `report` | `report.md` | Where to write the report that becomes the comment. |
| `runner` | `auto` | Whether to install the agent runner, which drives a real browser and needs node. `auto` installs it for `ci`, `agents` and `explore`. `always` and `never` do what they say. |

Every input reaches a script through `env:` rather than through an expression
inside a `run:` block, so an input carrying a quote cannot become a command.

The action runs `af ci` on every pull request. When the change is
[only plain prose](/docs/concepts/change-analysis#in-a-pull-request-check),
`af ci` starts no environment and the report says that the change is ready to
merge and why nothing ran. A fork that still needs the `antifailure:allow` label
is red whatever it changed.

Secrets reach the action through `env:`. A job that uses the action directly
names each one there. The reusable workflow instead passes pairs,
`AF_SECRET_<n>_NAME` and `AF_SECRET_<n>` for `n` from 1 to 12, one per variable
the manifest reads, and the action exports each pair under its name. That is
how the production database reaches the check without its name appearing in
any workflow file: `af change` writes the variables the manifest reads,
`database.source_url_env` among them, to its `secrets` step output, and the
workflow looks each one up by that name. A variable the caller already set
through `env:` is left alone.
One mapping is fixed: a `STRIPE_TEST_SECRET_KEY` in the environment is exported
as `STRIPE_SECRET_KEY` when the latter is unset, because a sandbox rule reads
the second name and the first is the one people create.

## Outputs of the action

| Output | What it carries |
| --- | --- |
| `command` | The command that ran. |
| `environment` | Whether `af change` selected an environment for this change. `true` or `false`. |
| `selected` | The checks `af change` selected, comma separated. |
| `handled` | Whether a control plane took the report. `true` only when it answered 200, and then the action leaves no comment, because the control plane maintains one. |

## When the control plane says no

With `control-plane` set, the action talks to it twice, and it treats a refusal
and an absence of an answer as different facts, because the job runs in your
repository and only one of them is yours to fix.

- **The credential is refused**, which the control plane answers with a 4xx and
  a sentence: a repository it does not know, a suspended organization, a commit
  with no check waiting on it. The job is not failed, the report goes on the
  pull request as a comment, and the last step warns with that sentence.
- **The report is refused** after a credential was issued. The check on the
  commit is waiting for exactly that report, so the step fails the job with the
  control plane's sentence, and the comment still carries the report.
- **The control plane does not answer**, a 5xx or no connection at all. The job
  is not failed for somebody else's outage. It warns, and the report goes on the
  pull request as a comment.
- **No workflow identity**, which is what GitHub gives a fork's pull request on
  purpose. Nothing is reported and nothing is failed.

A re-run of the job from the Actions tab is a new attempt of the same run, and
it is issued a credential of its own, so its verdict replaces the previous
attempt's on the check.

## Inputs of the reusable workflow

The customer's file calls `.github/workflows/check.yml` and passes these. The
workflow forwards each to the action of the same name, and adds the secrets
the manifest names, selected by name out of the caller's.

| Input | Default | What it does |
| --- | --- | --- |
| `dispatch` | `{}` | The caller's `workflow_dispatch` inputs as JSON, `toJSON(inputs)`. Empty or `{}` on a pull request, and then the command is `ci`. |
| `control-plane` | empty | Address of the control plane the run reports to. The example passes `vars.AF_CONTROL_PLANE` with the hosted address as its default. Empty skips the two calls to it and the job comments for itself. |
| `version` | empty | The Antifailure build to install, such as `build-20261212-153045-1a2b3c4`. The `build-` prefix is optional. Empty installs the newest build. |

The workflow has no `secrets` input of its own. `secrets: inherit` in the
caller is what lets it see them, and it is the reason the workflow exists as a
workflow rather than only as an action: a composite action cannot read a
caller's secrets, so every customer would otherwise name each one in their own
file.

## What the reusable workflow decides for you

The job is named `Antifailure rehearsal`, runs on `ubuntu-latest` with a thirty minute
timeout, and checks out with `fetch-depth: 0`. A `labeled` or `unlabeled` event
for any label other than `antifailure:allow` ends in seconds under the name
`Antifailure, label ignored`, so the last result stays. Everything else
runs, including `unlabeled` of the approval label, so a withdrawn approval
reaches `af ci` and is refused there rather than leaving the last result
standing. The concurrency group is one per branch and event, and a push
cancels the check it supersedes on a pull request, but never a dispatch from
the control plane, because "Run agents" must not kill the environment "Create
environment" is building.

## Calling the action directly

Most repositories never write the `uses:` line themselves. Call the action
directly when the job needs something of its own: a service container, a
runner with a particular label, or a step before the check. You then own the
checkout, the permissions and the secrets. This job seeds a Postgres service
container as a stand-in for production, and points the manifest's
`database.source_url_env` at it through `env:`, under the name the manifest
chooses, so the golden is built from data the job controls:

```yaml
jobs:
  antifailure:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      pull-requests: write
      id-token: write
    services:
      postgres:
        image: postgres:17
        env:
          POSTGRES_PASSWORD: postgres
        ports: ['5432:5432']
        options: >-
          --health-cmd "pg_isready -U postgres"
          --health-interval 5s
          --health-timeout 5s
          --health-retries 10
    steps:
      - uses: actions/checkout@v5
        with:
          fetch-depth: 0
      - name: Seed the stand-in
        run: psql postgres://postgres:postgres@localhost:5432/postgres -f fixtures/production-sample.sql
      - uses: antifailure/antifailure@v1
        with:
          version: build-20261212-153045-1a2b3c4
        env:
          PRODUCTION_DATABASE_URL: postgres://postgres:postgres@localhost:5432/postgres
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

Three things are on you in this shape that the reusable workflow otherwise
carries. The checkout must be `fetch-depth: 0`, or `af change` has no merge
base. Each secret is named under `env:`, and only those are visible; the
`secrets` output of `af change` lists the names the manifest expects. And an event about any
other label runs the check like any other event, so on a fork it turns an
approved result red until the approval label is added again. The engine refuses
an unapproved fork before it names an environment, which
[Forks](/docs/guides/github#forks) describes.

Related: [An environment per pull request](/docs/getting-started/pull-requests),
[GitHub](/docs/guides/github#the-reusable-workflow-and-the-action),
[the CLI reference](/docs/reference/cli).
