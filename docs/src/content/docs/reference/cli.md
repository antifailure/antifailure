---
title: Command reference
description: Every command and every flag, generated from the command tree itself.
sidebar:
  order: 1
---

Generated from the command tree, so it cannot fall behind the binary: a flag
added, renamed, or removed changes this page in the same commit, and the build
fails if it does not.

## Global flags

These work on every command.

| Flag | Default | What it does |
| --- | --- | --- |
| `-C`, `--directory` | - | Run as if you started in this directory. |
| `--no-color` | `false` | Do not use color. |
| `-o`, `--output` | `text` | Output format: text or json. |
| `-q`, `--quiet` | `false` | Print only the result. |
| `-v`, `--verbose` | `false` | Also print the cause of an error. |

## Flags on `af` itself

These work on `af` on its own rather than on a command under it.

| Flag | Default | What it does |
| --- | --- | --- |
| `--short` | `false` | With --version, print only the version number. |
| `--version` | `false` | Print the version, commit, and edition. |

## How output adapts

Text output is stable for the same input. There are no timestamps and no
durations in it, so a snapshot test, a diff and two CI logs of the same run
compare cleanly. Timestamps live in `--output json`, where a machine
wants them.

What does vary is layout, and only where there is a terminal to lay anything
out on. Colour, width and the live status line under a long run are decided
once, from the output stream, when the command starts.

| Variable | What it does |
| --- | --- |
| `NO_COLOR` | Any non-empty value turns colour off. It wins over everything, including `AF_FORCE_COLOR`. |
| `AF_FORCE_COLOR` | Any non-empty value turns colour on for a stream that is not a terminal, for a CI system that renders escape codes. |
| `AF_WIDTH` | Lay output out at this many columns rather than measuring the terminal. Clamped to between 40 and 200. |
| `AF_STAGE` | Set to `off` to keep the one-line status under a long running command, in place of the moving panel a color terminal gets. |

A stream that is not a terminal, a pipe, a file, or a CI log, is laid out at 80
columns and carries no escape sequences. That is what keeps the output of a
piped run identical from one machine to the next. `TERM=dumb` is
treated the same way.

## Commands

### `af change`

Show which tests your change needs, from its diff.

Lists what your diff touches and which checks cover it. If a check is
selected but cannot run, something changed and nothing will test it.

It does not say whether a change is safe. A file it does not recognize selects
every check. Without antifailure.yaml, it makes a draft from your repository and
does not save it.

In a GitHub Actions job it writes one output per check, so a later step can skip
work this change does not need.

'af test' uses this to choose which checks to run.

```
af change [flags]
```

```
# Compare with the base branch.
af change
# Compare with a ref you choose, or read a diff you already have.
af change --base origin/main
af change --diff pr.patch
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--base` | - | Git ref to compare against (default: this job's base branch). |
| `--branch` | - | Git branch to read antifailure.yaml for (default: the current branch). |
| `--diff` | - | Read a unified diff from this file, without running git. |
| `--head` | - | Git ref with your change (default: HEAD). |
| `-w`, `--write` | - | Also write the result to this file as Markdown. |

### `af chaos`

Break the app copy on purpose and check that it recovers.

Causes the failures listed under chaos in antifailure.yaml, one at a time, and
reports how the app copy recovered. Examples are killing a process, stopping or
freezing a container, and cutting a container off from the network.

The failures are real, but they only reach containers this app copy created.
The network proxy that blocks outside calls is never a target.

When a failure hits the database, writers keep saving rows during it.
Afterwards the command checks that every confirmed save is still there and that
no unknown row appeared.

Anything it could not check is reported as not checked. A failure that changed
nothing is refused. The command exits non-zero when a finding is set to fail
under policy in antifailure.yaml.

'af test' runs this for you when antifailure.yaml turns it on and your change needs it.

```
af chaos [flags]
```

```
# Cause the failures in antifailure.yaml and check the recovery.
af chaos

# Use another branch's app copy.
af chaos --branch fix-the-outbox

# Print the full result as JSON.
af chaos -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to break (default: the current branch). |

### `af ci`

Start an app copy, run every check, write a report, clean up.

The whole check in one command, for a pull request. It checks:

- migrations: if they apply to your data, what they lock, if a query of your app
  now reads the whole table, and if the release that is still running can work
  with them
- access rules in migrations: a table left open to every customer or every role
- user flows: your tasks (workflows in antifailure.yaml), in a real browser
- screens: the pages your change can reach, on a phone and a laptop
- data: your data rules (invariants in antifailure.yaml), and personal data left in the copy
- customers: if one can read what belongs to another, for the objects you list
  under security.access
- injection: if a value in an address runs as SQL, as a command or as a template
- dependencies: a new package that runs a script when it is installed, or that comes
  from a new place
- leaks: keys and personal data that a page shows
- side effects: more charges, emails or deletions than before your change
- outside calls: addresses your app called that antifailure.yaml does not name, and
  calls to internal addresses

The agents drive the tasks, your data rules are checked against the data, the
migrations are rehearsed against a temporary copy of the database, and what the
app copy reached for is summed up. Every finding is ranked by the policy block
in antifailure.yaml, which decides what fails the check and what is only
reported.

Reports written to a file leave out private rows returned by data checks.
Run 'af ci -o json' on your own computer to see those rows.

Web services get a short traffic test after all other checks. It uses the pages
that tasks opened in this run. Set load.enabled to false to skip it, or to true
for the full load run. If there is no traffic source, the full load run sends
only read requests, to the exact pages listed under load.safe_routes, or to the
home page if none are listed. This does not measure production traffic.

The short test always runs last and needs 90 seconds left. Only the full load run
can run at the same time as the agents, with load.during_agents or
--load-during-agents. The database insights then include the queries it made.

A change to code is compared with the commit it is based on, in a second app
copy driven the same way. With eight processors free the two run side by side,
and with sixteen the pages are checked beside them in a third. The others are
gone before load is measured. With fewer free they run one after another.

Every phase is timed. The run ends with a table of where the time went, the JSON
report carries the same list under phases, and each phase is on the event stream
as phase.started and phase.finished.

Cleanup happens whatever the outcome, including a failure and including an
interrupt, because an app copy that outlives its pull request is the leak this
product exists to prevent. It happens before the report is written, so a clean
up that left something behind is in the report rather than after it.

A real finding exits non zero, and so does a run that checked nothing, with a
code of its own. If setup blocks a task with an expectation, the default
policy returns 9 even when another task passed. Optional skips can still exit zero.
A browser dialog that stops the last step counts under policy.unevaluated,
which defaults to fail.

'af test' runs the checks your change needs and leaves the environment up. 'af ci' runs every check, then deletes it.

```
af ci [flags]
```

```
# What CI runs: up, migrate, test, load, gate, report, down.
af ci
# --report is Markdown for a person, --report-json is the same run
# for a program.
af ci --report report.md --report-json report.json --keep
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--baseline` | - | Compare queries and plans against a report saved on the base branch. |
| `--branch` | - | Name of the branch, defaulting to the checked out one. The files checked are always the ones checked out. |
| `--docs` | - | Where documentation links point. |
| `--keep` | `false` | Leave the app copy up, for debugging a failure. |
| `--load` | `false` | Generate load even when the manifest's load block is off. |
| `--load-during-agents` | `false` | Overlap only the full load run with the agents. The short test runs last. |
| `--no-cache` | `false` | Run every check again, even when nothing it reads has changed since its last run. |
| `--report` | - | Write the report here as well as to the terminal. |
| `--report-json` | - | Write the same report here as JSON, for a program to read. |
| `--runner` | - | Path to the runner's entry point. |
| `--save-baseline` | - | Save this run's queries and plans, to compare a later branch against. |
| `--timeout` | `30m0s` | Give up after this long. |

### `af coverage`

Show how many of your app's routes the last run reached.

Shows the route coverage saved by the last 'af ci' or 'af test'. It finds the
routes in your source code: pages, API handlers and scheduled routes. A route
counts when a browser test, an exploration, a load run or a scheduled call
reached it. Being the start path of a task (workflows in antifailure.yaml) is not
enough.

Reaching a route does not mean it was tested well. Routes from a framework
Antifailure does not recognize are missing from the total.

Use --refresh after you edit code or run 'af cron run'. It counts again against
your current code without running the tests again.

Use --draft to get a starter task for each group of pages no run has reached.
The drafts are printed and written to .antifailure/coverage-drafts.yaml. Your
antifailure.yaml is never changed. Each draft needs an expect before you rely on
it. --limit caps how many are drafted.

```
af coverage [flags]
```

```
# Show the coverage saved by the last run.
af coverage
af coverage --refresh
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--draft` | `false` | Draft a task for each group of pages no run has reached. Prints YAML and writes .antifailure/coverage-drafts.yaml. |
| `--limit` | `0` | With --draft, the most tasks to draft. 0 drafts one for every group. |
| `--max` | `25` | How many routes of each kind to list. |
| `--refresh` | `false` | Recount from the current code and antifailure.yaml, including scheduled calls made since the report. |

### `af cron`

Call the routes your hosting platform runs on a schedule.

A scheduled route is a URL your hosting platform calls on a timer, such as the
crons in vercel.json. Nothing calls them on a timer in an app copy, so use these
commands to call one yourself.

The call carries the bearer header your platform would send. The secret in it is
made for the app copy. It is never your production secret.

```
af cron
```

```
af cron list
```

Subcommands:

- [`af cron list`](#af-cron-list) List the scheduled routes and what each one calls.
- [`af cron run`](#af-cron-run) Call one scheduled route now.

### `af cron list`

List the scheduled routes and what each one calls.

```
af cron list [flags]
```

```
af cron list
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af cron run`

Call one scheduled route now.

Calls the route on its web service, with the method and bearer header your
platform sends, and prints the response status.

Any 2xx response passes. Use --expect-status to require one exact status, and
--expect-body to require some text near the start of the response. Anything else
prints the end of the response and exits 8.

```
af cron run <name> [flags]
```

```
af cron run tick
af cron run tick --expect-status 200 --expect-body ok
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to call (default: the current branch). |
| `--expect-body` | - | Require this text near the start of the response. |
| `--expect-status` | `0` | Require this exact status. Without it, any 2xx passes. |
| `--timeout` | `0s` | How long to wait for a response (default: the route's health_timeout, or 5 minutes). |

### `af doctor`

Check that this machine can run Antifailure.

Checks this machine and tells you how to fix each problem it finds. Exits 1
when a check fails. Warnings do not change the exit code.

```
af doctor [flags]
```

```
af doctor
af doctor -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--probe-checkout-runner` | `false` | Also open the browser from a runner inside this checkout. This runs code from the checkout, so only use it on code you trust. |

### `af down`

Delete the app copy and everything it created.

Deletes the containers, networks and database this app copy created. Each one
was written to a cleanup log before it was made, so nothing is missed after a
crash. To see what is running first, use 'af status'.

If one thing cannot be deleted, it still tries the rest. It then lists what is
left and exits 10. Run it again to retry.

On local Docker, two checkouts can run the same branch side by side. This
command leaves the other checkout's app copy alone.

```
af down [flags]
```

```
af down
af down --branch feature/checkout
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to delete (default: the current branch). |
| `--take-over` | `false` | Also delete an app copy whose checkout af cannot find, such as one from an older af. |

### `af env`

List and clean up the app copies on this machine.

An app copy is a temporary copy of your app. These commands work on every app
copy on this machine, whichever project created it. They read the containers
that exist now, so the list is always current.

```
af env
```

```
af env list
```

Subcommands:

- [`af env extend`](#af-env-extend) Keep an app copy longer, up to its maximum lifetime.
- [`af env list`](#af-env-list) List the app copies on this machine.
- [`af env prune`](#af-env-prune) Remove app copies older than a cutoff. Lists them unless you add --yes.
- [`af env pull`](#af-env-pull) Show what the control plane has recorded about an app copy.
- [`af env reap`](#af-env-reap) Remove app copies past their lifetime. Lists them unless you add --yes.

### `af env extend`

Keep an app copy longer, up to its maximum lifetime.

Moves the time an app copy expires, so 'af env reap' leaves it alone.

The limit is runtime.max_ttl, counted from when the app copy was created. If you
ask for more, you get the maximum and the command tells you.

```
af env extend <environment> [flags]
```

```
# Keep it for two more hours from now.
af env extend af-orders-feature-checkout-05ca6c --for 2h
af env extend af-orders-feature-checkout-05ca6c --for 2h --reason 'debugging the failing checkout'
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--for` | `4h0m0s` | How long to keep it, counted from now. |
| `--reason` | - | Why, saved with the extension. |

### `af env list`

List the app copies on this machine.

```
af env list
```

```
af env list
af env list -o json
```

### `af env prune`

Remove app copies older than a cutoff. Lists them unless you add --yes.

Lists the app copies on this machine that are older than a day. Without --yes it
removes nothing. Add --yes to remove what it listed. Use --older-than to change
the cutoff.

This covers every project on the machine, not only the current one. To remove
only app copies past their own lifetime, use 'af env reap'.

Use --orphaned to find what a killed run left behind: app copies with networks
and nothing running. Docker has about thirty address ranges for networks, and no
app copy can start when they run out. With --orphaned the cutoff is one hour.
Networks that Antifailure did not label are never touched.

```
af env prune [flags]
```

```
# List app copies older than a day. Removes nothing.
af env prune
# Remove what was listed.
af env prune --yes
# List, then remove, every app copy on this machine.
af env prune --older-than 0s
af env prune --older-than 0s --yes
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--dry-run` | `false` | List what would be removed and stop. This is the default. |
| `--older-than` | `24h0m0s` | Only app copies older than this. |
| `--orphaned` | `false` | Only app copies that have networks and nothing attached or running. |
| `--yes` | `false` | Remove what was listed. Without it nothing is removed. |

### `af env pull`

Show what the control plane has recorded about an app copy.

Prints an app copy's branch, state, preview URL and safe database copy version,
as recorded by the control plane. The control plane is the hosted or self-hosted
server behind the Antifailure console.

It changes nothing on this machine. You need to be signed in: run 'af login', or
set AF_CONTROL_PLANE_TOKEN to an engine token on a build machine.

```
af env pull <environment> [flags]
```

```
af env pull af-orders-feature-checkout-05ca6c
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af env reap`

Remove app copies past their lifetime. Lists them unless you add --yes.

Finds the app copies on this machine that have outlived the lifetime they were
created with. Without --yes it lists them and removes nothing. Use --yes in a
scheduled job.

Each app copy's lifetime comes from runtime.ttl in the project that created it.
Another project's settings never apply to it.

It skips an app copy that a command is using, and one with no recorded lifetime.
For those, use 'af env prune --older-than'. To keep an app copy longer, use
'af env extend'.

```
af env reap [flags]
```

```
# List app copies past their lifetime, then remove them.
af env reap
af env reap --yes
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--dry-run` | `false` | List what would be removed and stop. This is the default. |
| `--yes` | `false` | Remove what was listed. Without it nothing is removed. |

### `af eval`

Run your saved agent failures as regression tests.

```
af eval
```

```
af eval run suite.json
```

Subcommands:

- [`af eval run`](#af-eval-run) Run every test case in a suite file and keep each result.

### `af eval run`

Run every test case in a suite file and keep each result.

```
af eval run <suite.json> [flags]
```

```
af eval run suite.json --candidate HEAD
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--candidate` | `HEAD` | Git revision to test every case against. |

### `af explain`

Show every setting in use, or look up an error code.

Shows the settings in antifailure.yaml, including defaults. In CI, it hides
the description and SQL of each data check because other people can read
the job log. Run 'af explain -o json' locally to see both.

Give it an error code to see what the error means and what to do next.

```
af explain [code]
```

```
af explain
af explain AF-SEC-001
af explain -o json
```

### `af explore`

Send an AI agent to use your app and note what is confusing.

You give a goal, such as "upgrade to a paid plan", with no steps. An agent works
toward it in a real browser and writes down each place your app made that hard.
Goals are listed under explore in antifailure.yaml.

Findings are notes and never fail the command. A run that could not start is
reported as blocked. Each finding comes with the command that repeats it, because
the same seed makes the same choices.

Flags change the goal for one run and write nothing. --viewport takes phone
(390x844 with touch), tablet (768x1024), desktop (1440x900), or a size such as
1024x600, from 320 to 3840 a side. --budget takes a number of steps such as 8, or
a time such as 5m. --persona takes a test user from antifailure.yaml.

'af test' runs this for you when antifailure.yaml turns it on and your change needs it.

```
af explore [flags]
```

```
# Explore every goal in antifailure.yaml.
af explore
# One goal, as the owner, from the billing page, on a phone, in eight steps.
af explore --only upgrade-a-plan --persona owner --start /settings/billing --viewport phone --budget 8
# Print a task (workflows in antifailure.yaml) that repeats the exploration.
af explore --emit-workflow
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to use (default: the current branch). |
| `--budget` | - | The most this run may use: a number of steps such as 8, or a time such as 5m. |
| `--emit-workflow` | `false` | Print a task that repeats what was explored, in place of the report. |
| `--focus` | - | A sentence about what to look at. Its words decide which controls the agent tries first. |
| `--headed` | `false` | Show the browser window. |
| `--only` | - | Explore only these goals, by name. |
| `--persona` | - | Explore as this test user from antifailure.yaml. |
| `--runner` | - | Path to the runner's entry point. |
| `--seed` | - | Repeat a run with this seed, overriding the one in antifailure.yaml. |
| `--start` | - | Start at this path, such as /settings/billing. |
| `--viewport` | - | Window size: phone (390x844, mobile), tablet (768x1024), desktop (1440x900), or WIDTHxHEIGHT. |

### `af fidelity`

Show how closely this app copy matches production.

Lists each part of the app copy and says whether it is the real thing, a
stand-in, blocked or missing. The parts include your services, the data, the
test users and the outside APIs.

The percentage at the top counts the parts that match production. Parts that
could not be measured are left out of it and listed by name. Read the section
for the area you are changing, because the percentage covers everything.

To make this command fail when an area does not fully match, list the area
under fidelity.require in antifailure.yaml. It then exits 6, or 1 if the area
could not be measured.

```
af fidelity [flags]
```

```
af fidelity
af fidelity -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to check (default: the current branch). |

### `af github`

Run Antifailure on this repository's pull requests.

Pull request checks run in your own GitHub Actions, so the data with personal
details replaced stays on your runner. They need one Actions file, and
'af github init' writes it.

```
af github
```

```
af github init
```

Subcommands:

- [`af github init`](#af-github-init) Write the GitHub Actions file that checks every pull request.

### `af github init`

Write the GitHub Actions file that checks every pull request.

Writes .github/workflows/antifailure.yml. You need an antifailure.yaml first.
'af init' writes the same file when the repository has a github.com remote.

You can run it twice. It leaves an Actions file you edited alone unless you add
--force. If antifailure.yaml has no github block, it adds one with three
settings: the mode, whether to leave a comment, and the policy for forks.

It then prints the names of the secrets and the variable the check can use. Every
secret is optional, and values are never printed.

```
af github init [flags]
```

```
# Write .github/workflows/antifailure.yml and list the optional secrets.
af github init
# Replace an Actions file you edited with the template.
af github init --force
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--force` | `false` | Replace an Actions file that differs from the template. |

### `af golden`

Manage the copies of your production database.

A safe database copy is a copy of your production database with personal details
replaced. Each app copy gets its own database, branched from a safe database
copy.

'af golden refresh' copies production, replaces personal details, then scans a
sample for personal data. If the scan finds any, the copy is not published and no
app copy can use it.

```
af golden
```

```
af golden list
```

Subcommands:

- [`af golden gc`](#af-golden-gc) Remove old database copies. Lists them unless you add --yes.
- [`af golden list`](#af-golden-list) List the database copies that exist, and if each one passed the scan.
- [`af golden pull`](#af-golden-pull) Download a published safe database copy to this machine.
- [`af golden refresh`](#af-golden-refresh) Copy production, replace personal details, scan it and publish the copy.
- [`af golden verify`](#af-golden-verify) Scan a database copy for personal data again.

### `af golden gc`

Remove old database copies. Lists them unless you add --yes.

Lists which database copies would be removed and which would stay. Without
--yes it removes nothing. Every branch of this project on this machine shares
these copies, so read the list first.

It keeps the newest ones, as many as database.golden.retain says. --keep changes
that number for one run. It never removes the newest verified copy, or a copy
that an app copy or a saved replay test case is using. A copy that an earlier
version of af made goes as soon as there is a newer kind to use.

The copies of the databases under datastores are counted apart, and listed with
the name of the datastore in front.

--all removes every copy of this project, including the newest verified one, and
ignores the number to keep. If an app copy still uses one, --all --yes stops
and removes nothing. Add --with-environments to delete those app copies'
databases too. Their containers stay, so run 'af down' for them.

```
af golden gc [flags]
```

```
# List which copies would go and which would stay. Removes nothing.
af golden gc
af golden gc --yes
af golden gc --keep 3 --yes
# List, then remove, every copy, including the newest verified one.
af golden gc --all
af golden gc --all --yes
af golden gc --all --yes --with-environments
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--all` | `false` | Remove every database copy of this project, including the newest verified one. Without --yes it lists them and removes nothing. |
| `--branch` | - | Git branch to use (default: the current branch). |
| `--keep` | `0` | How many of the newest database copies to keep, overriding database.golden.retain. |
| `--with-environments` | `false` | With --all, also delete the database of every app copy that uses one. The containers stay, so run af down for them. |
| `--yes` | `false` | Remove what was listed. Without it nothing is removed. |

### `af golden list`

List the database copies that exist, and if each one passed the scan.

```
af golden list [flags]
```

```
af golden list
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af golden pull`

Download a published safe database copy to this machine.

Lets one machine read production and share the safe database copy with the
others. A machine that pulls never needs access to production. Set the shared
store with database.golden.storage and storage_url in antifailure.yaml.

Without a version it takes the newest complete one. After the download it scans
the data for personal data again on this machine. If the scan fails, the copy
cannot be used.

```
af golden pull [version] [flags]
```

```
af golden pull
af golden pull gv_20260830044013_74234e98
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af golden refresh`

Copy production, replace personal details, scan it and publish the copy.

```
af golden refresh [flags]
```

```
af golden refresh
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |
| `--json` | `false` | Print the refresh result as JSON. |

### `af golden verify`

Scan a database copy for personal data again.

Makes a temporary database from the database copy, scans it for personal
data, then deletes the temporary database. Run it after you change the rules
that replace personal details. Exits 7 when the scan finds personal data.

```
af golden verify <version> [flags]
```

```
af golden verify gv_20260830044013_74234e98
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af inbox`

Read the email and messages your app tried to send.

When your app sends a message through a captured provider, it is saved here and
never delivered. Links and codes are pulled out for you, so a test can follow a
sign-in link without parsing the email.

```
af inbox
```

```
af inbox list
```

Subcommands:

- [`af inbox get`](#af-inbox-get) Show one message in full.
- [`af inbox list`](#af-inbox-list) List the messages your app tried to send.
- [`af inbox wait`](#af-inbox-wait) Wait until a matching message arrives.

### `af inbox get`

Show one message in full.

```
af inbox get <number> [flags]
```

```
af inbox get 1
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--reveal` | `false` | Print codes, links and message bodies. Hidden by default, to keep them out of your logs. |

### `af inbox list`

List the messages your app tried to send.

```
af inbox list [flags]
```

```
af inbox list
af inbox list --to ada@example.com --limit 5
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--limit` | `50` | How many messages to show. |
| `--reveal` | `false` | Print codes, links and message bodies. Hidden by default, to keep them out of your logs. |
| `--to` | - | Only messages sent to this address. |

### `af inbox wait`

Wait until a matching message arrives.

Waits for a message that matches. It looks at messages that already arrived
first.

Some test users sign in with an emailed code or link. For them, it returns the
newest one sent after the wait began, or after --since. If there is none, it asks
the app copy's auth service for one. Use --no-mint to stop it asking. Auth
services limit how often they send to one address, so allow enough --timeout.

```
af inbox wait [flags]
```

```
# Wait until the message arrives or the time runs out.
af inbox wait --to ada@example.com
af inbox wait --subject 'Verify your email' --timeout 60s
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--no-mint` | `false` | Do not ask for a new code. Only wait for messages your app sends. |
| `--persona` | - | Wait for a message to this test user, by name. |
| `--reveal` | `false` | Print codes, links and message bodies. Hidden by default, to keep them out of your logs. |
| `--since` | `0` | Only messages with a sequence number above this. |
| `--subject` | - | Wait for a subject that contains this text. |
| `--timeout` | `1m0s` | How long to wait. |
| `--to` | - | Wait for a message sent to this address. |

### `af incident`

Save a real failure of your AI agent as a test case.

```
af incident
```

```
af incident list
af incident inspect billing-failure
```

Subcommands:

- [`af incident import`](#af-incident-import) Import a failure recorded by the SDK into this project.
- [`af incident inspect`](#af-incident-inspect) Show one recorded failure and what is missing from it.
- [`af incident list`](#af-incident-list) List the imported failures, including damaged records.
- [`af incident save`](#af-incident-save) Save a failure as a test case, with the wrong and the right result.

### `af incident import`

Import a failure recorded by the SDK into this project.

```
af incident import <capture.json>
```

```
af incident import capture.json
```

### `af incident inspect`

Show one recorded failure and what is missing from it.

```
af incident inspect <id>
```

```
af incident inspect billing-failure
```

### `af incident list`

List the imported failures, including damaged records.

```
af incident list
```

```
af incident list
```

### `af incident save`

Save a failure as a test case, with the wrong and the right result.

```
af incident save <id> [flags]
```

```
af incident save billing-failure --scenario billing --pointer /recommendation --original '"charge"' --expected '"review"' --table subscriptions
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--endpoint` | `/af-replay` | Path in your app that handles the replay. Your app must turn it on. |
| `--expected` | - | The right value, as JSON. The fix must produce it. |
| `--golden` | - | Safe database copy (golden) to use (default: the one named in the recording). |
| `--original` | - | The wrong value, as JSON. |
| `--owner` | `local` | Who owns this test case. |
| `--pointer` | - | JSON pointer to the value to check in the agent's result. |
| `--scenario` | - | Name for the test case. It cannot be changed later. |
| `--table` | - | Database tables to compare. |

### `af init`

Read your repository and write antifailure.yaml.

Reads your repository and writes a first antifailure.yaml: your services, their
ports, your migration command, and network rules based on the SDKs you use. It
never runs your code. Each setting names the file it came from.

When it is not sure, it asks. A common question is whether a Dockerfile in a
subfolder builds from that folder or from the repository root.

Use --answer id=value to answer a question ahead of time, or to change a value
it detected, such as a port. An unknown id is refused, with a list of the valid
ones. Services that share one folder are treated as one service, unless a single
file such as a compose file declares them separately.

New here? Run 'af setup'. It does this step and the rest of the first run.

```
af init [flags]
```

```
af init
af init --non-interactive --answer database.present=yes
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--answer` | - | Answer a question, or change a detected value, as id=value. Repeatable. |
| `--force` | `false` | Replace an existing antifailure.yaml. Your edits to it are lost. |
| `--non-interactive` | `false` | Do not ask questions. Use every default and report what was assumed. |

### `af insights`

Check your migrations and queries against production-like data.

Runs your migrations on a temporary database made from your safe database copy
and times each statement, so you see a slow migration before you deploy. It also compares query
plans before and after, and compares this app copy's queries with a report you
saved from your base branch.

If a migration removes something, it also runs your previous release against the
migrated database. During a rolling deploy, both releases use that database.

Exits 5 when a migration fails. Exits 8 when the previous release breaks, or when
a migration loses records, unless policy.migration_failed in antifailure.yaml is
set to warn or ignore. Exits 7 when your migrations could not be tested. Checks
you turned off are listed by name.

'af test' runs this for you when your change needs it.

```
af insights [flags]
```

```
# Test your migrations on a temporary database made from your safe copy.
af insights
# Save a report on the base branch, then compare with it on yours.
af insights --save baseline.json
af insights --baseline baseline.json
```

Subcommands:

- [`af insights live`](#af-insights-live) See what your users would notice while a migration runs.

| Flag | Default | What it does |
| --- | --- | --- |
| `--against` | - | Commit of the previous release, overriding antifailure.yaml. |
| `--baseline` | - | Compare with a report you saved earlier. |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--limit` | `20` | How many queries to show. |
| `--no-rehearsal` | `false` | Skip running the migrations. No temporary database is made. |
| `--runner` | - | Path to the runner's entry point. |
| `--save` | - | Save this report to compare with later. |

### `af insights live`

See what your users would notice while a migration runs.

Starts the release that runs today on a copy of your safe database copy, opens
its pages all the time, and runs your new migrations meanwhile. Then it says
which pages stood still or failed, for how long, and which tables were closed.

It opens the start pages of your workflows and the GET routes of your load block,
as a visitor who is not signed in. Name other pages with --route. Your app copy
has to be up: run af up first.

A page or a table that stops for longer than policy.migration_lock.fail_ms in
antifailure.yaml fails, which is 2 seconds unless you change it.

This is one run on one computer, and the times differ from run to run. On a copy
with fewer rows than production a migration is quicker than it will be there.

Exits 8 when people would wait too long or get errors, 5 when the migration
fails, and 7 when nobody can tell.

```
af insights live [flags]
```

```
# Open the pages of today's release while your migrations run.
af insights live
af insights live --route /orders --route /products
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--against` | - | Commit of the release that runs today, overriding antifailure.yaml. |
| `--route` | - | Page to open, such as /orders. Give it more than once for more pages. |

### `af invariants`

Run your data rules against this app copy's database.

A data rule (invariants in antifailure.yaml) is a SQL query that must return no
rows, such as "orders with no customer". It catches a flow that looks fine on
screen and saves bad data. List them under invariants in antifailure.yaml.

'af test' and 'af ci' run them while your tasks (workflows in antifailure.yaml)
run, and again after them. Use this command to run them on their own. Each query
runs in a read-only transaction with its own time limit, so it cannot change
data.

If a query returns rows, the command exits 8. It prints the rows on your own
computer, and only the rule name and the count in CI. If a query could not run,
policy.unevaluated decides whether the command fails.

A data rule with must_happen says what a run should have done. There is no run
here, so the command only says whether such a row is there now.

```
af invariants [flags]
```

```
af invariants
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to check (default: the current branch). |

### `af license`

Show the license status of this installation.

The community edition has no license and needs none. It includes app copies with
personal details replaced, blocked outside calls, captured email, agents, load
tests, insights and cleanup. None of it expires.

The enterprise edition is a separate program, built from the ee folder of the
same repository. It adds single sign on, SCIM, custom roles, SIEM streaming,
organization wide policy, customer owned runtime clusters, enterprise secret
managers and billing.

```
af license
```

```
af license status
```

Subcommands:

- [`af license install`](#af-license-install) Show how to set an enterprise license key. Stores nothing.
- [`af license remove`](#af-license-remove) Show how to stop using an enterprise license key.
- [`af license status`](#af-license-status) Show what this installation is licensed for.

### `af license install`

Show how to set an enterprise license key. Stores nothing.

```
af license install <key>
```

```
af license install AF-LICENSE-KEY
```

### `af license remove`

Show how to stop using an enterprise license key.

```
af license remove
```

```
af license remove
```

### `af license status`

Show what this installation is licensed for.

```
af license status
```

```
af license status
```

### `af load`

Send production-like traffic to the app copy.

Sends a mix of requests in the proportions your production traffic has, so you
can see which routes slow down or fail.

A route from your traffic data is only sent when load.safe_routes in
antifailure.yaml lists it. Leave out routes that charge a card or send email.

Exits 8 when a limit you set is exceeded. Exits 3 when you set a p95 limit and
there was no production number to compare with.

'af test' runs this for you when antifailure.yaml turns it on and your change needs it.

```
af load
```

```
af load smoke
```

Subcommands:

- [`af load compare`](#af-load-compare) Compare your change's speed with the base branch.
- [`af load run`](#af-load-run) Send production-like traffic for a minute.
- [`af load scenario`](#af-load-scenario) Send your scripted sequences of requests, many at once.
- [`af load smoke`](#af-load-smoke) Send a short burst of requests to check that every route answers.
- [`af load sql`](#af-load-sql) Load test the app copy's database directly with SQL.

### `af load compare`

Compare your change's speed with the base branch.

Starts a second app copy from your base branch, sends both the same requests and
reports what got slower. Both start from the same database copy with personal
details replaced. Use this to learn whether your change made a route slower.
'af load run' compares with production instead.

Each side gets a short warm-up that is not counted, then the two take turns in
rounds. Each route's result comes with a margin of error at 90 percent confidence
across all routes. If your limit falls inside that margin, the result is "too
close to say". More rounds or a longer --duration makes the margin smaller.

A difference fails the command only when load.comparison.thresholds sets a limit
for it. It then exits 8. It exits 3 when none of your limits could be measured.

With --sql it compares transactions sent straight to each database. This needs a
load.sql block. It reports p50, p95 and p99 for each transaction and statement,
and committed transactions a second.

With --image and --baseline-image it compares two database images under the same
app. Each defaults to database.image. Both use one safe database copy, so an
image that cannot open data written by the other is reported as a finding.

The base app copy is deleted at the end unless you add --keep. Your own app copy
keeps running.

```
af load compare [flags]
```

```
af load compare
af load compare --baseline origin/main --duration 60s
af load compare --sql --concurrency 16
af load compare --sql --baseline-image postgres:17-alpine
af load compare --seed 7 --keep
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--baseline` | - | Git ref to compare against, overriding load.comparison.base_ref. |
| `--baseline-image` | - | Database image for the base side, overriding database.image. With --image this compares two database builds on the same data. |
| `--branch` | - | Git branch to compare (default: the current branch). |
| `--concurrency` | `8` | How many clients each side runs at once, overriding load.sql.clients. Needs --sql. |
| `--duration` | `0s` | How long to send traffic to each side, overriding antifailure.yaml. |
| `--image` | - | Database image for your side, overriding database.image. Your app stays the same. |
| `--keep` | `false` | Keep the base app copy running, so you can look into a difference. |
| `--report` | - | Also write the comparison to this file. |
| `--rounds` | `0` | Rounds per side, 16 when not set. 1 measures each side once, base first. |
| `--scale` | `0` | Fraction of production's request rate to send to each side, overriding antifailure.yaml. |
| `--seed` | `0` | Seed for the order of requests. Both sides use the same one. |
| `--sql` | `false` | Compare the SQL workload from load.sql in place of HTTP requests. |
| `--think-time` | `0s` | How long a client waits between transactions, overriding load.sql.think_time. Needs --sql. |
| `--transactions` | `0` | Transactions each client runs, split across the rounds, overriding load.sql.transactions. Needs --sql. |
| `--warmup` | `0s` | Warm-up traffic sent to each side and not counted, 5s when not set. 0s sends none. |

### `af load run`

Send production-like traffic for a minute.

```
af load run [flags]
```

```
# Send the mix of routes from your traffic data.
af load run
af load run --duration 60s --scale 2
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--duration` | `1m0s` | How long to send traffic. |
| `--scale` | `1` | Multiplier on production's request rate. |
| `--seed` | `1` | Use the same number to send the same requests again. |

### `af load scenario`

Send your scripted sequences of requests, many at once.

A scenario is a list of HTTP requests sent in order, such as opening the billing
page and then submitting it twice. Many sessions run it at the same time.
Scenarios are declared under load in antifailure.yaml.

Every route must be listed in load.safe_routes. If one is not, the scenario is
blocked and nothing is sent. To click through pages in a browser, use 'af test'.

Exits 8 when a check in a scenario fails. Exits 3 when a scenario was blocked or
a check could not be measured.

```
af load scenario [flags]
```

```
af load scenario
af load scenario --only checkout --concurrency 20
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--concurrency` | `20` | The most requests to have running at once. |
| `--only` | - | Run only these scenarios, by name. |
| `--seed` | `1` | Use the same number to send the same schedule again. |

### `af load smoke`

Send a short burst of requests to check that every route answers.

Sends each route in load.safe_routes at least once, even when the burst is short.

```
af load smoke [flags]
```

```
af load smoke
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--duration` | `10s` | How long to send traffic. |
| `--scale` | `0.1` | Multiplier on production's request rate. |
| `--seed` | `1` | Use the same number to send the same requests again. |

### `af load sql`

Load test the app copy's database directly with SQL.

Runs many clients at once, each sending whole transactions straight to the
database. Use it to test a change to an index, a query or a database setting. To
test your app, use 'af load run'.

The statements come from a file in your repository, or from pg_stat_statements,
which records the queries that ran in this app copy. Those records do not include
the original values, so it generates values of the right type. It refuses to
write unless antifailure.yaml allows it.

It reports transactions a second, statement times and how many rows were touched.
It also samples how many clients were in a transaction at once and which ones
waited for a lock. Short waits can be missed, so those counts are minimums.

Exits 8 when a limit you set is exceeded, and 3 when the run proved nothing.

```
af load sql [flags]
```

```
# Run transactions straight against the database.
af load sql
af load sql --concurrency 16 --duration 2m --think-time 20ms
af load sql --only 'read one order' --transactions 500
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--concurrency` | `8` | How many clients run at once, each with its own connection. |
| `--duration` | `1m0s` | How long to run. |
| `--only` | - | Run only these transactions, by name. Repeat the flag for several. |
| `--seed` | `1` | Use the same number to run the same sequence again. |
| `--think-time` | `0s` | How long a client waits between transactions. |
| `--transactions` | `0` | How many transactions each client runs. Replaces --duration. |

### `af login`

Sign in to a control plane from this terminal.

Connects this machine to a control plane, the hosted or self-hosted server behind
the Antifailure console. It prints a short code and opens a browser. Approve the
code there to finish.

The token is saved in your operating system's credential store and is never
printed. By default it can read app copies and runs, and write events. It cannot
manage members, change policy or use a provider key.

Use --scope to ask for more, such as providers.write or tokens.manage. The
approval page shows what you asked for. No scope can read a stored key back.

Run 'af logout' to remove the token and revoke it.

```
af login [flags]
```

```
af login
af login --control-plane https://app.antifailure.dev --no-browser
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane to sign in to (default: AF_CONTROL_PLANE_URL, or the hosted one). |
| `--no-browser` | `false` | Print the address without opening a browser. |
| `--scope` | - | Ask for an extra permission, such as providers.write. Repeatable. |

### `af logout`

Sign out and revoke this machine's token.

Deletes the saved token from this machine and tells the control plane to revoke
it, so a copy of the token stops working too.

If the control plane cannot be reached, the token is still deleted here. The
command then tells you it was not revoked.

```
af logout [flags]
```

```
af logout
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane to sign out of (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af logs`

Show the logs of the app copy's services.

Prints the output of every service, or of one if you name it. Known secrets are
removed from the output. Read it before you share it.

```
af logs [service] [flags]
```

```
af logs
af logs web --tail 100
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--tail` | `200` | How many lines to show per service. |

### `af mask`

Replace personal data in the app copy with fake values.

Masking replaces personal data, such as names and email addresses, with fake
values. It reads your current database schema each time, so it sees columns you
added since the last run. A column no rule covers is reported to you.

Start with 'af mask init' to write the rules and 'af mask plan' to see what they
do.

```
af mask
```

```
af mask plan
```

Subcommands:

- [`af mask apply`](#af-mask-apply) Mask the data in this app copy's database.
- [`af mask crossstore`](#af-mask-crossstore) Check that a person gets the same fake identity in every database.
- [`af mask decide`](#af-mask-decide) Choose how to mask one column, and save it as a rule.
- [`af mask init`](#af-mask-init) Write masking.yaml with a rule for every column that needs one.
- [`af mask plan`](#af-mask-plan) Show what masking would do to each column.
- [`af mask preview`](#af-mask-preview) Show what a few rows would look like after masking.
- [`af mask verify`](#af-mask-verify) Scan the masked data for anything that still looks real.

### `af mask apply`

Mask the data in this app copy's database.

Overwrites an unmasked branch with fake values. This cannot be undone.
A branch made from a masked copy is refused. Masking twice can bring back
original values. Use 'af mask plan' and 'af mask preview' to try rules.
Run 'af golden refresh' to use them on a fresh copy.

```
af mask apply [flags]
```

```
# Mask an unmasked branch. This cannot be undone.
af mask apply
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to mask (default: the current branch). |

### `af mask crossstore`

Check that a person gets the same fake identity in every database.

If you use more than one database, the same person must get the same fake values
in all of them. If they do not, joins between the databases return nothing or the
wrong person. This command checks that.

It reads table definitions and no rows, so you can point it at production. It
runs its own test values through each database's rules for replacing personal
data and compares the results.

Set source_url_env on each datastore in antifailure.yaml to the name of the
variable that holds its connection string. The main database uses
database.source_url_env.

Exits 7 when the values do not match. Exits 1 when a database could not be read,
or when there were not two to compare.

```
af mask crossstore [flags]
```

```
# Reads table definitions and no rows.
af mask crossstore
af mask crossstore --branch main
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af mask decide`

Choose how to mask one column, and save it as a rule.

Writes the rule for one column to your masking file. It replaces the column's
existing rule or adds a new one, and leaves every other rule alone.

Write the column as schema.table.column, the way 'af mask plan' prints it. You
must give a reason with --why. It is saved in the file for the next reader.

```
af mask decide <table.column> <transform> [flags]
```

```
af mask decide public.maker_accounts.id preserve --why 'an operator account id, names no customer'
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose masking file to write (default: the current branch). |
| `--link` | - | A name to share between columns. Columns with the same link mask to the same values. |
| `--satisfies-checks` | `false` | Confirm that the masked values pass every CHECK constraint on the column. |
| `--why` | - | Why you chose this, saved in the file (required). |

### `af mask init`

Write masking.yaml with a rule for every column that needs one.

Reads your database schema and writes masking.yaml, with one rule per column. It
uses this app copy's database when one is running, and your source database
otherwise.

A column it recognizes, such as an email address, gets a matching rule.
Other Postgres text can be scrambled in place if a sample looks like codes
and passes the privacy checks. Length, punctuation and equal rows stay
visible. Use nullify to empty a nullable column.
Numbers, times and UUIDs usually keep their values.

It does not replace an existing masking.yaml unless you add --force.

```
af mask init [flags]
```

```
# Write masking.yaml from your database schema.
af mask init
af mask init --force
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--force` | `false` | Replace an existing masking file. Your edits to it are lost. |

### `af mask plan`

Show what masking would do to each column.

```
af mask plan [flags]
```

```
af mask plan
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |

### `af mask preview`

Show what a few rows would look like after masking.

Reads a few rows, masks them in memory and prints them. It writes nothing.

```
af mask preview [flags]
```

```
af mask preview
af mask preview --table users --rows 5
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--rows` | `3` | How many rows to show. |
| `--table` | - | Table to preview (default: the first one being masked). |

### `af mask verify`

Scan the masked data for anything that still looks real.

Reads a sample of every column it can read as text and looks for personal data.
Exits 7 when it finds any.

Columns it cannot read are listed. If such a column has no masking rule and its
name suggests a secret, the check fails. It also prints how many columns were
copied unchanged because no rule covered them.

'af test' runs this for you when your change needs it.

```
af mask verify [flags]
```

```
af mask verify
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to check (default: the current branch). |

### `af mcp`

Let your coding agent test its own changes, over MCP.

Starts an MCP server for this repository on standard input and output. Your coding
agent starts it. You do not run it yourself.

The agent picks what to test. It cannot turn off replacing personal details, open
the network, lower a limit or choose a database. Results use the same rules as
'af ci'.

The server only works on the checkout it starts in. A call that names another
project is refused. Progress, warnings and errors go to standard error.

https://antifailure.dev/docs/reference/mcp shows how to set up each client. There
is no hosted MCP URL. A browser client needs an authenticated Streamable HTTP
bridge that you run yourself.

```
af mcp [flags]
```

```
# Your MCP client starts this. In a terminal it waits and prints nothing.
af mcp
# If your client cannot set a working directory, use -C with the full path.
af mcp -C /path/to/your-project
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--tools` | `default` | Which tools to list at first: default, or all for a client that never shows the tools find_tools opens. |

### `af model`

Manage the AI model key the agents use on this machine.

The agents use an AI model to decide what to do on a page. You bring your own
key. It is stored on this machine, and calls go straight to the provider.

Without a key, the agents follow fixed rules. Tasks (workflows in antifailure.yaml)
still run in a real browser and still pass or fail. With a key, an agent can
follow a task you wrote as a plain sentence.

If you use a control plane, store the key there with 'af provider'. It encrypts
the key and limits what you spend on it each month.

```
af model
```

```
af model show
```

Subcommands:

- [`af model rm`](#af-model-rm) Remove a stored key.
- [`af model set`](#af-model-set) Store a key without putting it on the command line.
- [`af model show`](#af-model-show) Show which model and key a run will use.
- [`af model test`](#af-model-test) Check that the key works, with one cheap call.

### `af model rm`

Remove a stored key.

Removes the key from the keyring and from the encrypted local store. It cannot
remove a key set in your shell or in a .env file, and tells you when one is
still there. Removing a key that does not exist is not an error.

This does not revoke the key. If it leaked, revoke it at Anthropic or OpenAI
too.

```
af model rm <provider>
```

```
af model rm anthropic
```

### `af model set`

Store a key without putting it on the command line.

Saves a key in your system keyring. If there is no keyring, it uses the
encrypted local store, which is only as strong as its passphrase. It tells you
which one it used.

There is no --key flag, because a key on the command line ends up in your shell
history and in ps. The command asks for the key without showing it. You can also
use --stdin or --from-env.

This only stores the key. It does not create one at the provider.

```
af model set <provider> [flags]
```

```
# Read the key from a variable or a file, never from the command line.
af model set anthropic --from-env ANTHROPIC_API_KEY
af model set anthropic --stdin < key.txt
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--from-env` | - | Read the key from this environment variable, without asking. |
| `--stdin` | `false` | Read the key from standard input, one line. |

### `af model show`

Show which model and key a run will use.

Prints the provider, the model, the address, where the key was found and when it
last worked. The key itself is never shown. Compare the fingerprint to check
that it is the key you expect.

```
af model show
```

```
af model show
af model show -o json
```

### `af model test`

Check that the key works, with one cheap call.

Sends one real request for a single token, which costs a fraction of a cent. If
it fails, it tells you why: a revoked key, an empty balance, an unknown model, a
rate limit, or a provider that is down or unreachable.

Exits 5 when the provider is down, unreachable, too slow or limiting requests,
and 4 for other failures. With no key stored it says so and exits 0.
'af model show' remembers a success until you change the key.

```
af model test [flags]
```

```
# Make one cheap call to check the key.
af model test
af model test --timeout 10s
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--timeout` | `30s` | How long to wait for a response. A local model may need longer. |

### `af net`

See which outside hosts the app copy can reach, and why.

Outside calls are blocked by default. The egress block in antifailure.yaml chooses
what happens to each host. 'af net policy' and 'af net explain' show those rules,
and work without a running app copy.

```
af net
```

```
af net policy
```

Subcommands:

- [`af net explain`](#af-net-explain) Show what would happen to one request, and which rule decides.
- [`af net log`](#af-net-log) Show every outside call the app copy tried to make.
- [`af net policy`](#af-net-policy) Show the outside call rules, in the order they apply.
- [`af net record`](#af-net-record) Turn a real API's recorded responses into a mock.

### `af net explain`

Show what would happen to one request, and which rule decides.

Prints the result, the rule that decided it, and every other rule that matched.
It does not send the request.

```
af net explain <method> <url>
```

```
af net explain GET https://api.stripe.com/v1/charges
af net explain POST https://api.resend.com/emails
```

### `af net log`

Show every outside call the app copy tried to make.

Lists each outgoing request, allowed or blocked, with the rule that decided it.
Use it to check whether anything reached a service such as Stripe.

```
af net log [flags]
```

```
af net log
af net log --blocked --limit 20
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--blocked` | `false` | Show only blocked requests. |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--limit` | `200` | How many requests to show, most recent last. |

### `af net policy`

Show the outside call rules, in the order they apply.

Prints the most specific rule first. An exact host beats a wildcard, a longer path
beats a shorter one, and a named method beats any method. The order in
antifailure.yaml does not matter.

```
af net policy
```

```
af net policy
```

### `af net record`

Turn a real API's recorded responses into a mock.

Set record: true on a network rule, and the app copy saves the responses that API
sends. This command turns them into a fixture pack, a file of saved responses.
The next run can then answer from the file and not call the API.

It writes fixtures/<host>.json, or the path you give with --out. It also merges
the responses into .antifailure/recordings/<host>.jsonl. An existing pack is kept
unless you add --force.

Only the method, path, status, media type and response body are kept. Credentials
and personal data are removed from the body before it is saved. Query strings,
request headers and request bodies are never recorded.

```
af net record [flags]
```

```
af net record --host api.example.com
af net record --host api.example.com --dry-run
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to read (default: the current branch). |
| `--dry-run` | `false` | Show what the pack would contain without writing anything. |
| `--force` | `false` | Replace an existing pack. |
| `--host` | - | Host whose recorded responses to use. |
| `--out` | - | Where to write the pack, relative to the repository root (default fixtures/<host>.json). |

### `af oracle`

Compare how your change behaves with the last version.

Starts a second app copy from the version you are replacing. It sends both the same
requests in the same order, and reports every difference in the responses and in
the database. Both start from the same database copy with personal details
replaced. List the requests under oracle in antifailure.yaml.

Two UUIDs, two times within an hour of each other, or two very close numbers
count as the same. The report lists everything it ignored. It does not compare
events, outside calls, traces or query plans.

Exits 8 when a difference is at or above --fail-on. Your app copy keeps running.
The other one is deleted unless you add --keep.

```
af oracle [flags]
```

```
# Compare your change with the version it replaces.
af oracle
af oracle --baseline origin/main --fail-on minor
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--baseline` | - | Git ref to compare against, overriding oracle.base_ref. |
| `--branch` | - | Git branch to compare (default: the current branch). |
| `--fail-on` | - | Lowest severity that fails the command: none, minor, major, or critical. |
| `--keep` | `false` | Keep the other app copy running, so you can look into a difference. |
| `--report` | - | Also write the report to this file. |

### `af personas`

Make signed-in sessions for your test users.

Test users are listed under personas in antifailure.yaml. The agents sign in to
your app as them.

```
af personas
```

```
af personas session owner
```

Subcommands:

- [`af personas session`](#af-personas-session) Make a signed-in session for one test user.

### `af personas session`

Make a signed-in session for one test user.

Creates a session for a test user whose login is session. The test runner uses
this command to sign a browser in.

Add -o json to print the session. It is a credential, so do not print it in a
shared log. The text output shows no values.

```
af personas session <name> [flags]
```

```
af personas session owner -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to use (default: the current branch). |
| `--timeout` | `1m30s` | How long to wait for the session. |

### `af provider`

Manage the AI provider keys stored on your control plane.

Stores your Anthropic and OpenAI keys on the control plane, encrypted, and
limits what you spend on each one per month. Runs use your key. After you save a
key, you can only see its last four characters and a fingerprint.

You need extra permission for these commands. Sign in with the providers.write
scope: 'af login --scope providers.write'.

```
af provider
```

```
af provider list
```

Subcommands:

- [`af provider budget`](#af-provider-budget) Limit what you spend on a provider each month.
- [`af provider list`](#af-provider-list) List the stored keys and what each one may spend this month.
- [`af provider rm`](#af-provider-rm) Remove a stored key.
- [`af provider set`](#af-provider-set) Store or replace a key without putting it on the command line.

### `af provider budget`

Limit what you spend on a provider each month.

Sets the monthly limit in US dollars. A provider with no limit cannot spend
anything, so set one before your first run. 0 also means spend nothing.

```
af provider budget <provider> <usd> [flags]
```

```
af provider budget anthropic 50
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af provider list`

List the stored keys and what each one may spend this month.

Shows each provider's last four key characters, its monthly limit and what you
have spent. The full key is never shown.

```
af provider list [flags]
```

```
af provider list
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af provider rm`

Remove a stored key.

Removes the key from the control plane. Runs that need this provider are then
refused with a message that says why. Removing a key that does not exist is not
an error.

This does not revoke the key at the provider. If it leaked, revoke it there too.

```
af provider rm <provider> [flags]
```

```
af provider rm anthropic
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af provider set`

Store or replace a key without putting it on the command line.

Stores a key for anthropic or openai. If one is already stored, the new key
replaces it and the old one is revoked on the control plane. It tells you when
the new key is the same as the stored one.

There is no --key flag, because a key on the command line ends up in your shell
history and in ps. The command asks for the key without showing it. You can also
use --stdin or --from-env.

```
af provider set <provider> [flags]
```

```
# Asks for the key without showing it.
af provider set anthropic
af provider set anthropic --stdin
af provider set anthropic --from-env ANTHROPIC_API_KEY
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |
| `--from-env` | - | Read the key from this environment variable, without asking. |
| `--stdin` | `false` | Read the key from standard input, one line. |

### `af replay`

Repeat a saved agent failure, then check whether your change fixes it.

```
af replay <scenario> [flags]
```

```
af replay billing --candidate HEAD
```

Subcommands:

- [`af replay inspect`](#af-replay-inspect) Show one replay and the evidence it kept.
- [`af replay recover`](#af-replay-recover) Clean up the two app copies of an interrupted replay.
- [`af replay retire`](#af-replay-retire) Delete a test case's content and keep a record of why.

| Flag | Default | What it does |
| --- | --- | --- |
| `--candidate` | `HEAD` | Git revision with your fix. |
| `--timeout` | `20m0s` | Time limit for setup and replay. 20 minutes is the most allowed. Cleanup has its own limit. |

### `af replay inspect`

Show one replay and the evidence it kept.

```
af replay inspect <attempt>
```

```
af replay inspect rpl_example
```

### `af replay recover`

Clean up the two app copies of an interrupted replay.

```
af replay recover <attempt>
```

```
af replay recover rpl_example
```

### `af replay retire`

Delete a test case's content and keep a record of why.

```
af replay retire <scenario> [flags]
```

```
af replay retire billing --reason 'The billing workflow was removed'
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--reason` | - | Why you are retiring this test case. |

### `af runner`

Install and check the program that runs the browser tests.

The runner is a separate program that drives a real browser for 'af test'. It
needs Node. Its source ships with af. 'af runner install' copies it into place,
then downloads its dependencies and a browser.

```
af runner
```

```
af runner check
```

Subcommands:

- [`af runner check`](#af-runner-check) Check that the runner is ready to use.
- [`af runner install`](#af-runner-install) Install the runner and its browser.

### `af runner check`

Check that the runner is ready to use.

Checks the runner that 'af test' would use from this directory: its source, its
dependencies, your version of Node and the browser. Anything it could not check
is reported as not checked. If it skipped a broken runner on the way, it names
that one too.

Exits 0 when the runner is ready, 3 when something is missing or broken, and 9
when it could not tell.

```
af runner check [flags]
```

```
af runner check
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--probe-checkout-runner` | `false` | Also open the browser from a runner inside this checkout. This runs code from the checkout, so only use it on code you trust. |

### `af runner install`

Install the runner and its browser.

'af setup' does this step for you.

```
af runner install [flags]
```

```
af runner install
af runner install --skip-browser
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--from` | - | Copy the runner from this directory. |
| `--skip-browser` | `false` | Do not download the browser. |

### `af secret`

Store secrets for your app copies in an encrypted file.

Stores values your services need, such as API keys, in an encrypted file under
.antifailure. A run looks for a variable in your shell first, then in .env, then
here. 'af init' adds .antifailure to .gitignore.

Set AF_SECRET_PASSPHRASE before you use it. There is no default passphrase. The
file is only as safe as the passphrase and your disk. It is meant for one machine
and does not replace a secret manager for your team.

```
af secret
```

```
af secret list
```

Subcommands:

- [`af secret list`](#af-secret-list) List the names in the store.
- [`af secret rm`](#af-secret-rm) Remove a value from the store.
- [`af secret set`](#af-secret-set) Store a value without showing it.

### `af secret list`

List the names in the store.

Prints names only. No command prints a stored value.

```
af secret list
```

```
af secret list
```

### `af secret rm`

Remove a value from the store.

```
af secret rm <name>
```

```
af secret rm STRIPE_SECRET_KEY
```

### `af secret set`

Store a value without showing it.

Asks for the value without showing it, or reads it from standard input when
there is no terminal. You cannot pass the value as an argument, because it would
end up in your shell history and in CI logs.

```
af secret set <name> [flags]
```

```
# Asks for the value without showing it.
af secret set STRIPE_SECRET_KEY
af secret set STRIPE_SECRET_KEY --stdin
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--stdin` | `false` | Read the value from standard input, without asking. |

### `af setup`

Go from a new project to your first test run, step by step.

Does the whole first run. It checks this machine, installs the test runner,
writes antifailure.yaml and asks about your database. It then chooses rules to
replace personal details, makes the safe database copy, starts an app copy and
runs your tests.

You can stop and run it again. It skips the steps that are already done. Secrets
it makes for you are random and never printed. Secrets only you have, such as a
provider key, are asked for without being shown.

Without access to production, answer no and give a command that creates your
tables and fills them with test data. It is saved as database.seed. Without a
terminal, pass it with --answer. If production is named but has no value here,
setup uses a masked copy that is already on this machine.

--yes accepts the default for every question that has one. If a question has no
default, or a column needs a decision about personal details, it stops and prints
the --answer line to use. You can also put answers in a file with --answers.
Secrets are refused in answers, so set those as environment variables.

Exits 0 when every step is done and no task (workflows in antifailure.yaml)
failed. Exits 3 when it needs something from you, and lists what. Exits 8 when
a task failed.

```
af setup [flags]
```

```
af setup
af setup --yes --answers answers.yaml
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--answer` | - | Answer one question as key=value. Repeatable. Wins over --answers. |
| `--answers` | - | Read answers from a YAML or JSON file. |
| `--branch` | - | Git branch to set up (default: the current branch). |
| `--down` | `false` | Delete the app copy at the end (default: leave it running). |
| `--plan` | `false` | Print the steps and what was found. Runs nothing and writes nothing. |
| `--skip-test` | `false` | Stop once the app copy is running, without running the tests. |
| `--yes` | `false` | Accept the default for every question that has one. A question with no default stops the run. |

### `af start`

See where you are in the first setup and what to run next.

Checks each step of the first setup on this machine and gives you the one
command to run next. It runs nothing and writes nothing, so you can use it at
any time.

A step it cannot check without changing something is shown as not checked, with
the command that does check it. A warning does not stop the next command.

Exits 0 when nothing is broken, even if steps are left to do. Exits 3 when a
step is broken and must be fixed first.

New here? Run 'af setup'. It does the whole first run.

```
af start
```

```
# See where you are and what to run next.
af start
af start -o json
```

### `af status`

Show what is running for this branch.

```
af status [flags]
```

```
af status
af status -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to show (default: the current branch). |

### `af support`

Collect information for a bug report.

```
af support
```

```
af support bundle
```

Subcommands:

- [`af support bundle`](#af-support-bundle) Write a zip of logs, settings and machine checks, with secrets removed.

### `af support bundle`

Write a zip of logs, settings and machine checks, with secrets removed.

Writes a zip to attach to a bug report. It holds your settings, the 'af doctor'
result, the state of the app copy, recent service logs and recent outside calls.
Known secrets are removed first.

It lists every file it included, here and in contents.json inside the zip. Open
the zip and read it before you send it.

```
af support bundle [flags]
```

```
# Known secrets are removed. It lists every file it included.
af support bundle
af support bundle --archive af-support.zip
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--archive` | - | Where to write the zip (default: af-support-<time>.zip in this directory). |
| `--branch` | - | Git branch whose app copy to collect from (default: the current branch). |

### `af test`

Check your change and say if it is ready to merge.

Checks your change and gives one answer: ready to merge, not ready to merge, or
could not tell.

It reads what you changed since your branch left main, committed or not. It uses
the app copy that is up and restarts the services whose code changed. If none is
up, it starts one. The app copy stays up. Run af down to remove it.

It checks:

- migrations: if they apply to your data, what they lock, if a query of your app
  now reads the whole table, and if the release that is still running can work
  with them
- access rules in migrations: a table left open to every customer or every role
- user flows: your tasks (workflows in antifailure.yaml), in a real browser
- screens: the pages your change can reach, on a phone and a laptop
- data: your data rules (invariants in antifailure.yaml), and personal data left in the copy
- customers: if one can read what belongs to another, for the objects you list
  under security.access
- injection: if a value in an address runs as SQL, as a command or as a template
- dependencies: a new package that runs a script when it is installed, or that comes
  from a new place
- leaks: keys and personal data that a page shows
- side effects: more charges, emails or deletions than before your change
- outside calls: addresses your app called that antifailure.yaml does not name, and
  calls to internal addresses

The change decides which of these run. A change to your app runs your tasks, your
data rules, the screens and the security checks. A migration is also applied to
a second copy of your data. Web services get a short traffic test unless
load.enabled is false. With load.enabled set to true the full load run follows
the change, as do faults you turned on. One line names what
was left out and why. A change to your tests, or to a file it cannot classify,
runs everything. A change to nothing but documentation that no check reads starts
nothing.

Your checks run as well. A check is a command that passes or fails by its exit
code. A project that has only checks needs no app copy.

Use --scope app to check the whole app even when only prose changed.
Use --scope feature:profile for tasks and checks named profile or starting
with profile-. It checks all rules against bad data, but only expects new
rows for rules in that group. It does not judge the whole change.

--only is the quick path. It runs the tasks and checks you name on the app copy
as it is, and it does not say if the change is ready to merge. If that copy is
older than the code on disk, one line says so.

af ci makes the same checks on an app copy of its own, runs all of them, and
removes the app copy.

A task is blocked when it could not be tested, for example because the browser
crashed. Blocked does not count as a failure of your app, and it is never a pass.
The command exits 8 when a task or a data rule fails, and 9 when nothing could be
tested. Under the default policy, missing setup for a task with an expectation
also exits 9. Any other problem exits as it does in af ci.

If you use a control plane and your organization turned on Artifact storage,
videos, traces and screenshots are uploaded to it. Set AF_ARTIFACTS=local to keep
them on this machine.

```
af test [flags]
```

```
af test
af test --only checkout --headed
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--attempts` | `2` | How many times to try a task before deciding its result. |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--ci` | `false` | Run in CI mode, which always uses a new database. |
| `--concurrency` | `0` | The most tasks marked independent to run at once. 0 uses AF_CONCURRENCY when it is set, or else the smaller of 4 and your CPU count. |
| `--headed` | `false` | Show the browser window. |
| `--journey-number` | `0` | Choose a completed path by number, starting at 1, with --save-journey. |
| `--journey-part` | - | Continue one group of waiting paths with ID:NUMBER from a stopped local recording. |
| `--no-cache` | `false` | Run every check again, even when nothing it reads has changed. |
| `--only` | - | Run only these tasks, by name. |
| `--replay-decisions` | - | Compare the same scope on a new local copy with a saved decision file. |
| `--replay-journey` | - | Compare one completed path on fresh copies without continuing the full run. |
| `--runner` | - | Path to the runner's entry point. |
| `--save-decisions` | - | Save web tasks and data checks from a disposable local copy to a new file. |
| `--save-journey` | - | Alongside --save-decisions, save one completed path to a separate file, preferring a failure. |
| `--scope` | `change` | Check the change, the whole app (app), or a group of tasks and checks (feature:NAME). |

### `af token`

Manage the tokens your CI uses to reach the control plane.

An engine token lets CI, or an engine you host, report to the control plane. Put
it in AF_CONTROL_PLANE_TOKEN. It belongs to your organization, so it keeps
working after you leave. It can send events and read app copies. It cannot reach
keys, members or other tokens.

You need extra permission for these commands. Sign in with the tokens.manage
scope: 'af login --scope tokens.manage'.

```
af token
```

```
af token list
```

Subcommands:

- [`af token create`](#af-token-create) Create an engine token and show it once.
- [`af token list`](#af-token-list) List the engine tokens and when each was last used.
- [`af token rm`](#af-token-rm) Revoke an engine token.

### `af token create`

Create an engine token and show it once.

Creates a token and prints it. Copy it now, because it cannot be shown again. If
you lose it, create another and revoke this one.

The name is a label for the list, so name it after where you will use it.

```
af token create <name> [flags]
```

```
# Copy the token now. It is shown only once.
af token create ci
af token create ci --control-plane https://app.antifailure.dev
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af token list`

List the engine tokens and when each was last used.

Shows every engine token, including revoked ones. It shows each token's prefix
and never the full token. Use the prefix with 'af token rm'.

```
af token list [flags]
```

```
af token list
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af token rm`

Revoke an engine token.

Revokes a token at once, so the next request that uses it is refused. Give the
prefix that 'af token list' shows, or the full id. Revoking a token twice is not
an error.

```
af token rm <id or prefix> [flags]
```

```
af token rm afe_1a2b3c4d
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane (default: AF_CONTROL_PLANE_URL, or the hosted one). |

### `af traffic`

See how much of your production traffic a load test covers.

A traffic profile counts what production serves: which routes, how often, how
many requests at once, and the p95 time of each route. Load tests use it to send
a realistic mix. It also shows which busy routes your load test misses.

A profile holds only counts and times for each route. It has no request bodies,
headers, query strings or identifiers, so you can commit it. Pull request checks
need it committed, because they cannot reach production.

Set its path in load.traffic.profile. Set the oldest age you accept in
load.traffic.max_age. An older profile is refused.

```
af traffic
```

```
af traffic show
```

Subcommands:

- [`af traffic record`](#af-traffic-record) Make a traffic profile from a trace export or an access log.
- [`af traffic show`](#af-traffic-show) Show what production serves and which routes a load test sends.

### `af traffic record`

Make a traffic profile from a trace export or an access log.

Reads a file you already have and writes the profile. It opens no network
connection. The input is load.source_config.path, or --from. The output is
load.traffic.profile, or --out.

An OpenTelemetry trace export (OTLP/JSON) gives the routes, the rate, the p95
times and the most requests at once. An access log in combined format gives only
the routes and the rate, and the profile says so.

```
af traffic record [flags]
```

```
# Read a trace export or an access log you already have.
af traffic record
af traffic record --from telemetry/traces.json --out .antifailure/traffic.json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |
| `--from` | - | Read this file, overriding load.source_config.path. |
| `--out` | - | Write the profile here, overriding load.traffic.profile. |

### `af traffic show`

Show what production serves and which routes a load test sends.

Prints the traffic profile, busiest route first, and marks each route a load
test would send. A route with no mark is one your load test does not cover.

At the end it prints the safe_routes lines that would cover the rest. Copy the
ones that are safe to call into antifailure.yaml. A profile older than
load.traffic.max_age is refused.

```
af traffic show [flags]
```

```
af traffic show
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af up`

Start an app copy for the current branch.

Starts a temporary copy of your app. It builds your services, makes a database
from the safe database copy (the 'af golden' commands manage it), closes the
network and starts everything. If it is interrupted, 'af down' cleans up what it
made.

An app copy can start with a problem, such as a test user that could not be
created. The command still exits 0. The text output prints a Degraded line for
each problem and the JSON output lists them under degraded, so check there too.

It ends with a table of how long each phase took.

```
af up [flags]
```

```
af up
af up --rebuild --hud
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to start an app copy for (default: the current branch). |
| `--fresh` | `false` | Start with a new database and delete the one this app copy has now. |
| `--hud` | `false` | Show a live dashboard, or one line per event when there is no terminal. |
| `--only` | - | Start only these services and what they depend on. Separate names with commas or repeat the flag. |
| `--rebuild` | `false` | Build every image again, even when an identical one exists. |

### `af update`

Update af to the newest version.

Downloads the newest community build and checks its SHA256 checksum. It replaces
this program and the runner source that ships with it. If you installed the
browser runner, it installs the new one too, and exits with an error when that
fails. Your shell profile and project files are not changed.

If you installed af with a package manager, update it there. Enterprise builds are updated through their own distribution. Use --check to see the newest version without changing anything. Use --prefix only for an old install that keeps the program in a separate directory.

```
af update [flags]
```

```
af update
# See the newest version without changing any file.
af update --check -o json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--check` | `false` | Show the newest version without changing any files. |
| `--prefix` | - | Original install prefix, for an old install with a separate program directory. |

### `af version`

Print the version, commit, and edition.

```
af version [flags]
```

```
af version
af version --short
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--short` | `false` | Print only the version number. |

### `af volume`

See how much of your production data an app copy has.

A volume profile records the size of your production database: row counts, table
and index sizes, partitions, and how many distinct values the join columns have.
'af fidelity' uses it to tell you how much of that an app copy holds.

It holds no data. The numbers come from Postgres statistics, so no row is read.
You can run it against production and commit the result. Pull request checks need
it committed.

Set its path in database.volume.profile. Set the oldest age you accept in
database.volume.max_age. An older profile is refused.

```
af volume
```

```
af volume show
```

Subcommands:

- [`af volume record`](#af-volume-record) Measure the size of your production database and save it.
- [`af volume show`](#af-volume-show) Show the saved size of your production database.

### `af volume record`

Measure the size of your production database and save it.

Connects to the database that database.source_url_env names and writes the
profile to database.volume.profile, or to --out. It reads only Postgres
statistics and never a row. A read-only role on a replica is enough.

```
af volume record [flags]
```

```
# Connects to the database that database.source_url_env names. Reads no rows.
af volume record
af volume record --out .antifailure/volume.json
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |
| `--out` | - | Write the profile here, overriding database.volume.profile. |

### `af volume show`

Show the saved size of your production database.

Prints the saved profile, largest table first. A profile older than
database.volume.max_age is refused.

```
af volume show [flags]
```

```
af volume show
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch to use (default: the current branch). |

### `af watch`

Watch the agents test your app live in the terminal.

Runs your tasks (workflows in antifailure.yaml) and shows every agent on one
screen. Each pane shows the agent's task, its test user, its current step and a
picture of its browser, updated about once a second. It prints the result at the
end. It does not run the extra checks of your pages that 'af test' runs.

Move between panes with the number keys, the arrows or tab. Press f to make one
fill the screen and q to quit.

Pictures need a terminal that can draw them, such as iTerm2, kitty or one with
sixel graphics. Other terminals show text. If detection fails, for example inside
tmux, set AF_IMAGES to iterm2, kitty, sixel or off. The pictures are not sent to
the control plane.

```
af watch [flags]
```

```
af watch
af watch --only checkout
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--attempts` | `0` | How many times to try a task. |
| `--branch` | - | Git branch whose app copy to test (default: the current branch). |
| `--headed` | `false` | Show the browser window as well. |
| `--no-images` | `false` | Do not draw pictures. |
| `--only` | - | Run only these tasks, by name. |
| `--runner` | - | Path to the runner's entry point. |

### `af webhook`

Send a test webhook, such as a Stripe event, to your app.

Sends your app the webhook a provider would send, signed the way that provider
signs it. Your app's own signature check runs as it does in production.

```
af webhook
```

```
af webhook list
```

Subcommands:

- [`af webhook list`](#af-webhook-list) List the providers and events you can send.
- [`af webhook trigger`](#af-webhook-trigger) Send one signed webhook to your app.

### `af webhook list`

List the providers and events you can send.

```
af webhook list
```

```
af webhook list
af webhook list stripe
```

### `af webhook trigger`

Send one signed webhook to your app.

Sends the event to the provider's webhook_path in antifailure.yaml, or to
--path. It is signed with the same secret your app received. Exits non-zero when
your app answers with a redirect or with a status of 400 or above.

```
af webhook trigger <provider> <event> [flags]
```

```
af webhook trigger stripe checkout.session.completed
af webhook trigger stripe invoice.paid --set id=in_123 --set amount_paid=4900
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--branch` | - | Git branch whose app copy to use (default: the current branch). |
| `--path` | - | Path to send to (default: the provider's webhook_path). |
| `--secret` | - | Signing secret (default: the one your app received). |
| `--service` | - | Service to send to (default: the first reachable one). |
| `--set` | - | Set a field in the event, as key=value. |

### `af whoami`

Show who this machine is signed in as.

Asks the control plane who the saved token belongs to, so you see whether it
still works. Use --offline to read the saved details without a network call.
Those can be out of date.

```
af whoami [flags]
```

```
af whoami
af whoami --offline
```

| Flag | Default | What it does |
| --- | --- | --- |
| `--control-plane` | - | Address of the control plane to ask (default: AF_CONTROL_PLANE_URL, or the hosted one). |
| `--offline` | `false` | Show the saved details without asking the control plane. |

