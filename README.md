<p align="center">
  <a href="https://antifailure.dev/home/antifailure-demo.mp4">
    <img src=".github/antifailure-demo-poster.jpg" width="860" alt="Watch a 75 second demo. Antifailure finds a migration that locks the orders table for 9.5 seconds, before it ships." />
  </a>
</p>

<p align="center">
  <a href="https://antifailure.dev/home/antifailure-demo.mp4"><strong>Watch the 75 second demo</strong></a>
</p>

<p align="center">
  <img src=".github/banner.svg" alt="Antifailure. Know what happens before you deploy, on a disposable production twin." />
</p>

<p align="center">
  <strong>A disposable copy of your production stack for every pull request.</strong><br>
  Test your change with real data, real traffic and simulated users before you merge.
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

## What it does

Antifailure makes a temporary copy of your app for each pull request. We call
that copy a **twin**. It has your services, your Postgres database with personal
data masked, and stand-ins for APIs such as Stripe. Antifailure tests your
change there, reports what broke, and deletes the twin.

It helps you find:

* **Slow or blocking migrations.** It runs your migrations on a masked copy of
  your data and shows which ones lock or rewrite a table.
* **Broken user flows.** You describe a task in plain English. An agent does it
  in a real browser and gives you a video and steps to reproduce any failure.
* **Slower queries.** It compares query plans with your base branch.

Your real customers are kept out of it:

* **Personal data is masked.** Antifailure then scans a sample of the copy. If
  it finds personal data, the copy cannot be used.
* **Outside calls are blocked by default.** You choose which APIs to allow or
  mock, so a test does not charge a card or email a customer.

## Try it

You need Docker. You do not need an account.

```bash
curl -fsSL https://antifailure.dev/install.sh | sh
cd your-project
af setup
```

`af setup` reads your project, writes `antifailure.yaml`, starts a twin and runs
your first tests. It asks before it uses a production database. Without one, the
twin starts with your tables and no data.

After that, you need three commands:

```bash
af up     # start a twin
af test   # test your change
af down   # delete the twin
```

On Windows, install with `irm https://antifailure.dev/install.ps1 | iex`. The
[quickstart](https://antifailure.dev/docs/getting-started/quickstart) covers each
step.

## Configure it

All settings are in `antifailure.yaml`. This is part of the one in
`examples/next-app`:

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

## Run it on every pull request

Add this job to a GitHub Actions workflow. `af init` can write it for you. The
results appear as a comment on the pull request.

```yaml
jobs:
  check:
    uses: antifailure/antifailure/.github/workflows/check.yml@v1
    secrets: inherit
```

If a migration stops the app from starting, `af ci` and `af test` check whether
the previous version starts on the same masked data. When it does and masking
cannot explain the database error, the default `migration_failed` policy
blocks the merge with exit code `8`. Otherwise the report explains what kept
the check from reaching a conclusion. Fetch the base branch and its history
so the check can compare both versions.

A syntax error or missing table needs no masking check. For a value that is
too long or a number that overflows, the check uses the migration file and
line to find the affected columns. When it can identify only the tables, it
checks the replacements across those tables. For a failed conversion it
leaves the value out of the report.

If Postgres rolled back a new key, index or `CHECK`, the check reads the definition
in the failing statement. Without a line number it needs one pending
definition with the same name. An ambiguous key or an index that uses an
expression leaves the result open.

For a `CHECK`, Antifailure looks at the columns the expression uses. For
example, a replacement that keeps the length of a phone number can prove
that it exceeds a limit. It cannot prove that the number starts with a
particular digit. A subquery or a function that may read other data leaves
the result open.

If the test copy loses its connection or runs out of space, the report
says what stopped the test and how to retry. A migration that raises the
same error itself still fails. So does a migration that hits a timeout
it set. A message from a migration tool alone cannot prove an interruption.

If Postgres reports a resource limit that Antifailure cannot confirm,
the answer is “Could not tell”. The stricter of `policy.migration_failed`
and `policy.unevaluated` applies. The command exits with a nonzero status
even if both rules only warn.

Locks already measured still count. If the interrupted file rolls back,
Antifailure compares records from earlier files that committed. If it
cannot separate their changes, it says so and uses the stricter rule.
It skips plan comparisons on an unfinished copy.

## Use it from your coding agent

Run one of these in your project:

```sh
claude mcp add antifailure -- af mcp
codex mcp add antifailure -- af mcp
```

Your agent can then test its own changes. It cannot turn off masking, open the
network or lower your pass criteria. See the
[setup for Cursor, VS Code and other tools](https://antifailure.dev/docs/reference/mcp).

## Supported databases

| Tested on the real service | Tested on a simulated service |
| --- | --- |
| Docker, any Postgres server, Neon, Supabase, DBLab | Aurora, Cloud SQL, Xata |
| RDS and Azure, one full run each | |

Aurora, Cloud SQL, RDS and Azure need the enterprise edition. See
[how to set up each one](https://antifailure.dev/docs/providers/databases).

## Contributing and license

[CONTRIBUTING.md](CONTRIBUTING.md) explains how to build and test Antifailure.

Antifailure is MIT licensed, except for the `ee` directory. That directory holds
the enterprise features and uses the Antifailure Enterprise License. See
[LICENSING.md](LICENSING.md).
