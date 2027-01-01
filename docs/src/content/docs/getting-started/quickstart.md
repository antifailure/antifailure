---
title: Quickstart
description: Install Antifailure, start a temporary copy of your app, test a change on it, and delete it.
sidebar:
  order: 1
---

Antifailure makes a temporary copy of your app, tests your change on it, and
deletes it. We call that copy an environment, or a twin. This page takes you
from nothing to your first test on your own machine.

You need Docker. You do not need an account.

## Install and run

```bash
curl -fsSL https://antifailure.dev/install.sh | sh
cd your-project
af setup
```

On Windows, run `irm https://antifailure.dev/install.ps1 | iex` in PowerShell.
[Install options](/docs/getting-started/install) covers other folders, older
builds and WSL.

`af setup` does every step on this page, in order:

1. Checks your machine.
2. Installs the browser the tests use.
3. Reads your project and writes `antifailure.yaml`.
4. Asks whether to copy a production database, and masks the copy.
5. Starts an environment.
6. Runs your tests.

If it needs something from you, it stops and tells you what. Fix that and run
`af setup` again. It continues from the same step.

To see the steps without running anything, use `af setup --plan`.

### Useful options

| Option | What it does |
| --- | --- |
| `--yes` | Accepts every default. It still stops for masking decisions. |
| `--answer key=value` | Answers one question. `--answers FILE` reads answers from a file. |
| `--skip-test` | Stops once the environment is running. |
| `--down` | Deletes the environment at the end. |
| `-o json` | Prints the result as JSON. |

Never put a secret in an answer. `af setup` refuses it, and reads secrets from
your environment variables or a hidden prompt.

`af setup` exits with 0 when everything worked, 3 when it needs something from
you, and 8 when a test failed.

## Run one step at a time

Use these commands when you want to control each step. `af start` shows where
you are and which command comes next. It changes nothing.

### 1. Check your machine

```bash
af doctor
```

It checks Docker, disk space, ports and your network. It explains how to fix
anything it finds.

### 2. Install the test browser

```bash
af runner install
```

This downloads Chromium and needs Node 22.6 or newer. Only `af test` uses it.
Run `af runner check` if a test cannot start the browser.

### 3. Create antifailure.yaml

```bash
af init
```

It finds your services, their ports, your migration command and the APIs you
call. It only reads files and never runs your code. It asks when it is unsure.

Read the file before you go on. The
[settings reference](/docs/reference/manifest) explains every key.

### 4. Copy your database (optional)

Do this if you want to test with real data. `antifailure.yaml` names the
variable that holds the connection string, under `database.source_url_env`. Use
a read only connection.

```bash
af secret set PRODUCTION_DATABASE_URL
af golden refresh
```

The second command copies the database, replaces personal data and scans the
result. If the scan finds personal data, the copy is not saved. Your environments
never see the connection string.

Without this step, the environment has your tables. It has data only if you set
`database.seed` or fetch a copy from a teammate. See
[No production access?](/docs/concepts/goldens#no-production-access). [Masking](/docs/concepts/masking) explains how to choose what is
replaced.

### 5. Start an environment

```bash
af up
```

It builds your services, gives them their own database and blocks outside calls
you have not allowed. The first run is slower because it builds the images. Run
`af explain` first to see the plan.

While it runs, `af status` shows the services and `af logs` shows their output.

### 6. Test your change

```bash
af test
```

It reads what you changed, committed or not, and runs what that change needs. An
agent does each task listed under `workflows` in a real browser. A new migration
also runs on a second copy of your data, to measure what it locks. At the end you
get one answer:

```
  ok    sign in                      passed in 4.1s
  ok    place an order               passed in 11.7s

Problems
  fail A migration held locks on orders for at least 2.0s, the strongest was AccessExclusiveLock.

  Not ready to merge
  1 problem to fix.
```

The answer is ready to merge, not ready to merge, or could not tell. A line below
it names what your change did not need, and why.

If no environment is up, `af test` starts one. If one is up, it keeps the
database and restarts only the services whose code changed. To run one task
quickly, use `af test --only "place an order"`.

Each task has a result:

| Result | Meaning |
| --- | --- |
| `pass` | The task worked. |
| `fail` | Your app did the wrong thing. |
| `flaky` | It worked on some tries. |
| `blocked` | The test could not run, for example because the browser crashed. |
| `unverified` | The test ran but could not confirm the result. |

Videos, screenshots and logs are in `.antifailure/artifacts/<environment>`.

You do not need an AI model key. With one, agents can read pages they have not
seen before. Add a key with `af model set anthropic`.

### 7. Check outside calls

```bash
af net log
```

It lists the outside calls your app made and which were blocked. To check one
address, run `af net explain GET https://api.stripe.com/v1/charges`.
[Network rules](/docs/concepts/egress) explains how to allow or mock an API.

### 8. Delete the environment

```bash
af down
```

It removes everything the environment created. If your machine lost power, run
`af env prune` to remove what was left behind.

## Next steps

* [Test every pull request](/docs/getting-started/pull-requests) in GitHub
  Actions. `af init` can write the workflow file for you.
* [Write your own tests](/docs/guides/workflows) in plain English.
* [Fix a build](/docs/guides/build) if `af init` guessed wrong.
