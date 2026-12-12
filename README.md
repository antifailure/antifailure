<p align="center">
  <a href="https://antifailure.dev/home/antifailure-demo.mp4">
    <img src=".github/antifailure-demo-poster.jpg" width="860" alt="Watch a run. Antifailure catches a migration that rewrites six million rows and holds an AccessExclusiveLock on the orders table for 9.5 seconds, on the twin, before it ships." />
  </a>
</p>

<p align="center">
  <a href="https://antifailure.dev/home/antifailure-demo.mp4"><strong>Watch a 75 second run</strong></a>
</p>

<p align="center">
  <img src=".github/banner.svg" alt="Antifailure. Know what happens before you deploy, on a disposable production twin." />
</p>

<p align="center">
  <strong>A disposable copy of your production stack for every pull request.</strong><br>
  Masked Postgres, contained third-party APIs, and agents that use your app like people.
</p>

<p align="center">
  <a href="https://antifailure.dev/docs">Documentation</a> &middot;
  <a href="https://antifailure.dev/docs/getting-started/quickstart">Quickstart</a> &middot;
  <a href="https://antifailure.dev/changelog">Changelog</a> &middot;
  <a href="CONTRIBUTING.md">Contributing</a> &middot;
  <a href="SECURITY.md">Security</a>
</p>

<p align="center">
  <a href="LICENSING.md"><img src="https://img.shields.io/badge/license-MIT%20except%20ee%2F-101014" alt="MIT licensed, except the ee directory" /></a>
</p>

Changes ship from `main`. Every green commit is built, published and deployed,
and [How a change ships](CONTRIBUTING.md#how-a-change-ships) says what to check.

---

## Why it exists

The question before a risky deploy is always the same, and the usual ways of
answering it answer a different question.

| What you do before shipping | What it does not tell you |
| --- | --- |
| Run the suite against a seeded database | How long the migration holds a lock at production's row counts. Four seconds on an empty database is ninety on a real one. |
| Click around staging | Whether the path that charges a card would have charged one, because staging reaches the vendor too. |
| Read the migration in review | Whether that `ALTER TABLE` rewrites the table. The statement does not say. It depends on the server version and on the type it is coming from. |
| Ship behind a flag and watch | Nothing, until customers are already on it. |

Antifailure answers them by building the thing you were going to deploy to,
one copy per branch, and then destroying it.

## What it does

**A masked copy of production, and the masking is proved.** The rules compile
to SQL and run in resumable chunks, deterministic, so one customer maps to the
same fake customer across every table and every refresh. A scanner then reads
the result back with the detectors that would find a leak, sampling rows, and
signs an attestation recording the sample size it used. An unverified golden
cannot be branched, and that is enforced in code rather than in a checklist.

**A network the application cannot get around.** Every environment sits on a
network with no route out. The only thing on both networks is a sidecar that
owns the namespace, so a client that ignores its proxy variables has nowhere to
send the packet. Interception is by DNS, which is what makes it work for
runtimes with no proxy support and for SDKs that bundle their own client. Each
host gets one of seven modes: `block`, `allow`, `sandbox`, `capture`, `mock`,
`emulate` and `synth`. For inspected HTTP traffic, a live credential on the way out is
refused rather than redacted. Opaque TLS connections need an explicit allow
rule naming the host and port; their credentials and message contents cannot
be inspected.

**Agents, not scripts.** A workflow is a sentence. The runner drives a real
browser through the accessibility tree, signs in the way a person does with a
password, a magic link out of the captured inbox, a one time code or TOTP, and
answers with `pass`, `fail`, `flaky`, `blocked` or `unverified`, a video, a
trace and steps to reproduce. A failure caused by the runner is classified as
such and never counted against your application.

**Database review the branch makes possible.** Pending migrations are rehearsed
on a throwaway branch of the golden, every statement timed on its own, with
`pg_locks` sampled every 250 milliseconds from a second connection because a
lock held by a statement in flight is invisible to the session holding it.
Whether a statement rewrites a table is answered by an event trigger rather
than by reading the SQL. Query plans and `pg_stat_statements` are diffed
against a baseline saved on the base branch.

## Try it

Docker. No account, no control plane, nothing calls home. A Postgres
connection string you are allowed to read from is optional: with one, every
environment holds a masked copy of that database; without one it holds the
schema your migrations create.

```bash
curl -fsSL https://antifailure.dev/install.sh | sh

af start          # where you are on this machine, and the single next command
af runner install # the agent runner, which drives a real browser and needs node
af init           # reads your repo, writes antifailure.yaml
af golden refresh # only if the manifest names a production database: set that
                  # variable first, and this makes the masked copy once
af up             # database branch from the golden, built services, sealed network
af test           # agents run your workflows and return verdicts with evidence
af down           # every resource it created, gone
```

On Windows, install from PowerShell with
`irm https://antifailure.dev/install.ps1 | iex`, and the commands are the same.
[The quickstart](https://antifailure.dev/docs/getting-started/quickstart#on-windows)
covers where it puts things and the code signing it does not have yet.

The refresh is the one conditional step. `af init` writes
`database.source_url_env` only when the repository already names its
production variable; with no source, or once a verified golden exists on the
machine, `af up` is the next command, and `af start` says which.

`af start` is the one to remember. It reports every step of that list as
observed on this machine right now and names the one command to run next, so a
first run you walked away from is one you can walk back into. It runs nothing
and writes nothing.

When the checkout has a GitHub remote, `af init` also writes the workflow that
checks every pull request, and installing the GitHub App opens a pull request
adding the same file. The whole of it is one job that calls a reusable
workflow, so no secret has to exist before the first check runs:

```yaml
jobs:
  check:
    uses: antifailure/antifailure/.github/workflows/check.yml@v1
    secrets: inherit
```

The manifest is the whole configuration surface. Nothing about an environment
is configured anywhere else.

```yaml
version: 1
name: next-orders

services:
  - name: web
    kind: web
    path: .
    port: 3000
    health_path: /api/health
    migrate: "psql $DATABASE_URL -v ON_ERROR_STOP=1 -f migrations/0001_init.sql"
    build:
      strategy: dockerfile
      dockerfile: Dockerfile

database:
  provider: docker
  version: 17
  masking_rules: masking.yaml

egress:
  default: block

workflows:
  - name: read-the-spend-by-customer
    description: >-
      As the visitor, open the orders page and check that a customer out of the
      branch is on it, in a table rather than in the empty state.
    persona: visitor
    start_path: /
    expect:
      - "Katherine Johnson"
```

That manifest is `examples/next-app/antifailure.yaml`, and it runs. Beside it
are `examples/go-api` and `examples/django-api`, and
`examples/github-workflow.yml` is the file that turns the same run on inside
GitHub Actions: one job calling `.github/workflows/check.yml`, which runs
`action.yml` and leaves one comment on the pull request that it edits in place.

## Your coding agent can run it

`af mcp` serves the rehearsal tools to an agent over the Model Context
Protocol. It is started by an MCP client rather than typed, in the checkout it
should serve, and it speaks the protocol on standard input and output, so
running it in a terminal looks like it has hung. It needs no account, no
control plane and no model key of its own.

Run either of these in the checkout:

```sh
claude mcp add antifailure -- af mcp
codex mcp add antifailure -- af mcp
```

The [MCP reference](https://antifailure.dev/docs/reference/mcp) has the current
configuration for Gemini CLI, Cursor, Windsurf, VS Code, Cline, Continue,
Claude Desktop, the ChatGPT desktop app, JetBrains AI Assistant and Zed. The
built in transport is local STDIO. Browser clients need an authenticated
Streamable HTTP service, and Antifailure hosts no such endpoint.

The part worth reading twice is what an agent cannot do with it. The agent
chooses the hypothesis and Antifailure chooses the safety controls, and that is
a property of the schemas rather than a convention the tools ask an agent to
respect. There is no argument on any tool that can disable sanitization, widen
the egress policy, lower a threshold, name a database or skip the rehearsal,
and unknown fields are refused rather than ignored. So an agent cannot weaken
an experiment in order to make its own change pass. Thresholds come from the
`policy` block of your manifest, and the verdict comes from the same evaluator
`af ci` uses, so a tool call and a pull request check cannot disagree about the
same change.

| Tool | What it does |
| --- | --- |
| `rehearse_migration_safety` | Applies the branch's pending migrations to a throwaway branch of a masked copy of production and reports the slow statements, the tables Postgres rewrote, the locks and their durations, and what the schema linter objected to at production's table sizes. Returns a `run_id`. |
| `inspect_egress_firewall` | What the environment may reach, what it reached, and whether containment held. Read only. Reports whether a sandbox credential was really swapped on the way out, which is the case that otherwise looks identical to a working one. |
| `get_rehearsal_run` | Status, and the verdict once it has finished. Evidence is paginated. |
| `cancel_rehearsal_run` | Asks a run to stop at the next point it can tear down safely, rather than killing it and leaking the environment. |

A run answers `PASS`, `FAIL` or `INCONCLUSIVE`. `INCONCLUSIVE` is not a weaker
`PASS`: an experiment that did not finish says nothing about the change. The
[MCP reference](https://antifailure.dev/docs/reference/mcp) has the rest.

## What is in here

| Path | What it is |
| --- | --- |
| `engine` | The Go engine and the `af` command. Orchestration, masking, verification, egress policy, insights, the journal, and the MCP server. |
| `runner` | The agent runner. TypeScript, because it drives Chromium, and installed beside `af` rather than downloaded. |
| `sdk/typescript` | Explicit local capture and strict replay for a customer's agent. Optional, with content capture off by default. See [agent replay](docs/src/content/docs/guides/agent-replay.md). |
| `schemas` | The JSON Schemas that are the source of truth. The Go types mirror `schemas/manifest.v1.json` and a test fails when they drift. |
| `examples` | Three applications that run: a Next.js app, a Go API, a Django API. |
| `web` | The optional control plane: organizations, policy, aggregated reports, billing. |
| `console` | The signed-in dashboard. |
| `www` | The marketing site, published to antifailure.dev. |
| `docs` | The documentation site, published under antifailure.dev/docs. |
| `deploy` | Container images and the Helm chart for self-hosting the control plane. |
| `infra` | Terraform for the hosted control plane. |
| `tools` | The build gates. Most of the rules this repository holds itself to are programs in here, not conventions. |
| `ee` | The enterprise edition, never compiled into the community binary, images or chart. |

## What is proven

Four words are used about every component in
[docs/plan/STATUS.md](docs/plan/STATUS.md) and they are not interchangeable.
**proven** means the code exists, its tests pass, and the behaviour has been
exercised end to end against the real thing. **written** means it passes its
tests against a fake and has never talked to the real service. **planned**
means specified, not built. **mixed** means the parts are genuinely in
different states, and the row says which are which.

Proven does not mean it runs in CI. A suite that needs a real vendor account
cannot run on a fork's pull request, so the rows below say where each one ran.

| Database provider | Exercised against | Runs in CI |
| --- | --- | --- |
| Docker | A real daemon and a real Postgres, with nothing left behind across repeated runs | Yes |
| Neon | The real Neon API. Found three bugs a fake would have agreed with. | No, by hand |
| Supabase | The real Supabase Management API, zero skips. Took four runs, and all three bugs it found were orderings rather than states. | No, by hand |
| DBLab | A real Database Lab Engine over a ZFS pool. Found a clone that left the API before its dataset was released. | No, by hand |
| pgurl | A real Postgres server, which is the whole of this provider's service | Yes |
| Aurora | A fake RDS control plane with a real Postgres behind it, and not AWS. Nobody who wrote the provider has an Aurora account, so this row is **written**, not proven. | Yes, against the fake |
| Cloud SQL | A fake Cloud SQL Admin API with a real Postgres behind it, and not Google Cloud. The only Google billing account available is closed, so this row is **written**, not proven. | Yes, against the fake |
| Azure Database for PostgreSQL | A fake Azure Resource Manager control plane with a real Postgres behind it, and one complete private run against real Azure on 2026-09-13: golden restore, mask and verify over `verify-full` in 420.3 seconds, a branch in 518.3 seconds, a write on the branch that did not reach the source, the listing, and teardown to an empty inventory. That is one run at one row, so this row is **written**, not proven. | Yes, against the fake |
| RDS for PostgreSQL | A fake RDS control plane with a real Postgres behind it, and one live run against real AWS on 2026-09-14: a golden published and listed as verified, a branch restored in 389 seconds, isolation checked in both directions, the branch refusing the source's own password, and everything torn down to an empty account. That is one run at one size, so the path is proved and the timing is not, and copy on write stays unproven. | Yes, against the fake |

The interface they all implement declares 26 behaviours in
`engine/conformance/db.go`, and a provider that cannot support one skips it by
name rather than passing quietly. The suite is itself proved able to fail: a
provider that violates exactly one guarantee has to go red in that named
behaviour, and a positive control asserts the same behaviours pass rather than
skip.

`docs/plan/STATUS.md` carries the same treatment for every other component, and
it is updated in the same pull request as the code.

## How it compares

| | Seeded fixtures | Shared staging | A preview environment | Antifailure |
| --- | --- | --- | --- | --- |
| Data | Invented, and shaped like nothing | Production's, often unmasked | Empty, or shared with every other branch | Production's schema and volume, masked, and the masking verified before it can be branched |
| Isolation | Per test run | One environment, everyone in it | Per branch | Per branch, including the database |
| Third party calls | Mocked inside your process, so untested paths still reach out | Reach the vendor | Reach the vendor | Contained at the network, with a mode per host and a live key refused |
| Migration cost | Not measured | Measured against staging's row counts, which are not production's | Not measured | Rehearsed per statement on production's row counts, locks sampled |
| What is left behind | Nothing | Drift | Usually cleaned on merge | Journaled before creation, compensated on teardown, and a leak detector that fails the build |

## Status and license

What keeps working is written down surface by surface in
[what is stable](https://antifailure.dev/docs/reference/stability) rather than
made as a blanket claim: a manifest declaring `version: 1`, the
commands with their flags and exit codes, the JSON each command documents
under `--output json`, the provider interfaces, and the error codes. That page
also names what is deliberately not covered, which is the half worth reading
first.

Builds are reproducible, and that is a gate rather than an aspiration: two
builds in two directories with two caches produce an identical archive,
checked in CI on every pull request. CI builds the one platform its runner is,
linux on amd64. The other three come out of the same script with only the
target operating system and architecture changed, which is an argument for
them rather than a measurement of them.

Every build carries `checksums.txt.sigstore.json` and `sbom.spdx.json`, and so
does every release from v1.0.0: the checksums and a bill of materials read out
of the built binaries, each signed with cosign keyless so there is no public key
to fetch. The verification commands are on
[the page for verifying a build](https://antifailure.dev/docs/security/releases).
Neither is a claim you have to take on trust, because a build that ran them
carries both files and v0.1.0 and v0.1.1 carry neither.

Contributions are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers building
locally, running the gates and structuring commits.

MIT, except the `ee` directory of this repository, which is under the
Antifailure Enterprise License. Nothing under `engine` imports it and a build
archive carries no enterprise source, so a build you download is MIT throughout. The boundary is proved rather than asserted: a CI job deletes `ee`,
builds and tests the engine from what is left, and then inspects the binary it
shipped for enterprise package paths.
