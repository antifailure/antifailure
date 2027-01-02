---
title: Antifailure for a CLI or library
description: Running the tests, type checker and linter of a project that has no server, with checks in the same verdict as everything else.
sidebar:
  order: 31
---

Most of what Antifailure does needs a running application: a database to
branch, services to start, a page to drive. A command line tool or a library
has none of that. Its proof is a test suite, a type checker and a linter, and
until now those had to be wrapped in a terminal workflow that judged their
printed text.

`checks` is the direct answer. Each entry is one command, and its exit status
decides whether it passed. A project with nothing but checks brings no
environment up, so there is no Docker, no database and nothing to tear down.

When a test suite fails, the report names the tests that broke and shows their
messages. A suite that exits without an error but says it ran no tests is
reported as blocked, because it proved nothing.

## A Go library

```yaml
version: 1
name: mathx

checks:
  - name: unit-tests
    description: Every package's tests pass.
    command: go
    args: ["test", "./..."]
    inputs: ["*.go", "*/*.go", "go.mod", "go.sum"]

  - name: vet
    description: The standard static checks report nothing.
    command: go
    args: ["vet", "./..."]
    inputs: ["*.go", "*/*.go", "go.mod", "go.sum"]
```

`command` is the program and `args` are its arguments, one per entry. Nothing
is passed through a shell, so a pipe, a redirect or `&&` will not work. If a
check needs one, put the steps in a script and name the script as the command.

The `inputs` lines are explained in the cache section below. They tell
Antifailure which files a check's result depends on, and they are optional.

## A Node package

```yaml
version: 1
name: slugify-kit

checks:
  - name: unit-tests
    description: The test suite passes.
    command: npm
    args: ["test"]
    inputs: ["src/*.ts", "test/*.ts", "package.json", "package-lock.json"]

  - name: types
    description: The type checker accepts every file.
    command: npx
    args: ["tsc", "--noEmit"]
    inputs: ["src/*.ts", "tsconfig.json", "package.json"]
```

A check runs the one program it names. When that program is `npm`, `pnpm`,
`yarn` or `bun` and the run is in CI, the packages your lockfile names are
installed first if they are missing. When it is `pytest`, they come from
`uv.lock`, `poetry.lock`, `Pipfile.lock` or your requirements files, and go into
a virtual environment outside your checkout. If the machine has no uv, poetry or
pipenv, Antifailure fetches uv 0.13.17, poetry 2.5.3 or pipenv 2026.13.1. A tool
that is already there is used as it is. On your own machine nothing is
installed, and the report tells you which command to run. For any other program,
install what the tests need in the workflow before `af ci`. Packages from a
private registry also have to be installed there, because a check is not given
your registry's token.

A check with neither `service` nor `image` runs as the user who started
Antifailure. It is not handed the credentials the run uses, but it could read them out
of the running process. So declare one beside a database only when you trust the
tests, and every package they load, with that database's address. A check with
`image` runs in its own container. A check with `service` shares that service's
environment. See
[what a check can reach](/docs/reference/manifest#what-a-check-can-reach).

## What `af ci` does with checks only

With checks and nothing else, `af ci`:

1. Reads the manifest and checks it the same way it does for any project.
2. Does not bring an environment up. No container is started, no database is
   branched, and there is nothing to tear down afterwards.
3. Runs each check in the order it is declared, one at a time, in the
   directory that holds the manifest, or in `cwd` when a check sets one.
4. Writes one report with every check's verdict and exits.

Each check ends in one of three verdicts:

| Verdict | What it means | Counts against the change? |
| --- | --- | --- |
| `pass` | The command exited with its `expect_exit`, which is `0` unless set. | No. |
| `fail` | The command exited with another status, or it ran past its `timeout`. | Yes. The run fails with AF-AGT-026, exit code 8. |
| `blocked` | The command could not run, because it is not installed, ran no tests, or ends by saying it could not reach Docker while `af` could not reach it either. Nothing was learned about the change. | It is no failure of the change, and it is no pass. The run fails with AF-AGT-007 unless `policy.unevaluated` is `warn` or `ignore`. If every check is blocked and there are no `workflows`, `policy.workflows_unverified` has to be `warn` or `ignore` too. |

`policy.check_failed` decides what a `fail` does to the pull request. It
defaults to `fail`. Set it to `warn` to record a failing check without blocking
the merge:

```yaml
policy:
  check_failed: warn
```

Run one check by name with the `--only` flag, for example `af test --only unit-tests`.

## A CLI with screens or prompts

Some command line tools take over the terminal. They draw menus, read single
keystrokes, or ask questions and wait. A check cannot drive those, because a
check only looks at the exit status. Keep the checks for everything the tool
does without a screen, and add a [terminal workflow](/docs/guides/terminal) for
the screens:

```yaml
checks:
  - name: unit-tests
    command: go
    args: ["test", "./..."]
    inputs: ["*.go", "*/*.go", "go.mod", "go.sum"]

terminal_workflows:
  - name: menu-opens
    description: >
      Start the tool. The main menu should appear with the list of commands.
    command: ./bin/mytool
    screen:
      rows: 24
      cols: 80
    input: ["<down>", "<enter>"]
    expect:
      - '"Choose a command"'
```

One thing changes when a manifest has a terminal workflow. A manifest with
any workflow, terminal workflow or service is no longer checks only, so `af ci`
brings the environment up for it as it does for any other project. Keep the
terminal workflows out of the manifest that holds the library's checks if
those checks should stay environment free.

## Reading the report

A passing run looks like this:

```
  checks
  pass  unit-tests      go test ./...           4.1s
  pass  vet             go vet ./...            1.7s

  2 passed, 0 failed, 0 blocked
```

A failing check names the command it ran and the status it got:

```
  checks
  fail  unit-tests      go test ./...           4.1s
      exit status 1, expected 0

  1 passed, 1 failed, 0 blocked
```

The sample above is the shape of the output, not a recording. The exact layout
can change between releases.

Run the same command with the same arguments yourself to see the same failure.
A check is a command that you could run by hand, and that is the reason it is
trustworthy.

## Adopting it in GitHub Actions

A project with only checks uses the same workflow file as any other project.
Add the file the [GitHub guide](/docs/guides/github) describes. Nothing about the
checks changes the workflow.

## The result cache

A check that declares `inputs` is cached. Antifailure keys the result on:

- the contents of every file that matches an input, and the paths of those
  files,
- the `command`, `args`, `cwd`, `service` and `expect_exit`,
- the variables the check declares in `env`: whether each is set, and a keyed
  fingerprint of its value. The value itself is never stored,
- and, for a check that runs in a service, the digest of that service's image.

When the key has not changed since a passing run, the check is not run again.
The report says so and when the earlier run happened:

```
  pass  unit-tests      passed (cached: ran 3h ago on a1b2c3d, inputs unchanged)
```

Only passes are cached. A failing check runs every time, so a fix is seen at
once. Pass `--no-cache` to force every check to run.

Antifailure answers a check from a record only when its inputs are unchanged.
Records are kept outside the repository, in the user's cache directory, and each is
signed with a key derived for that repository from a key that lives in the user's
configuration directory, so nothing committed to the repository can stand in for a
result. A record that fails its check is ignored, the check runs, and the row says so.
A result answered from a record is always shown as cached with when it ran.

Reads are on by default on your own machine. They are off in CI, and when the run
judges a pull request. CI is any of the usual markers, such as `CI`, `GITHUB_ACTIONS`
or `GITLAB_CI`, and a pull request is a run whose CI system names the branch it
goes to, or a `pull_request` event. Writes happen everywhere, so the next run on a branch can use
them. Set `AF_CHECK_CACHE=1` to turn reads on explicitly, including in CI. Only do
that where the checks run code you trust. A check that runs as the same user can read
the signing key, and then it can forge a pass. Set `AF_CHECK_CACHE=0` to turn reads
off anywhere, or pass `--no-cache` for one run. The manifest cannot turn reads on or
off.

Three rules for `inputs`:

- Each entry is a glob relative to the directory that holds the manifest.
  `*` matches within one directory, so `**` does not reach into subdirectories.
  List each directory depth your code uses, as the Go example does with `*.go`
  and `*/*.go`.
- A glob that matches no files blocks the check. A check with nothing to
  watch cannot say whether anything changed.
- A check with no `inputs` is never cached, so it runs every time.

**Declare `inputs` only on checks whose result depends on nothing outside
those files.** The cache cannot see a database, the network, the clock,
environment variables, or any file that is not in `inputs`. A test that reads
a database, calls an API, or depends on the current time gives a different
answer on a later run with the same key, and the cache will keep the old
answer. Declare inputs on pure checks: unit tests of source code, a type checker,
and a linter run over source. Leave them off anything else.

## Troubleshooting

**`check could not start: command not found`**

The program named in `command` is not on the `PATH` of the machine running
`af ci`. The check is `blocked`, which means it says nothing about the change.
Install the program, or give its full path. A check runs the program directly, so `npm`
must be installed for a Node check, and `go` for a Go one.

**`inputs matched no files`**

A glob in `inputs` matched nothing, so the check was blocked rather than run.
Usually the path is wrong, or the directory layout is one level deeper than the
glob expects. Check each entry against the directory that holds the manifest.

**`check timed out`**

The command ran past its `timeout`, which is ten minutes unless set. The check
is `fail`, because a command that hangs is a finding. If the suite is honestly
slower than that, raise `timeout`, up to two hours. A check that needs longer
than that is a job, not a check.

Related: [terminal workflows](/docs/guides/terminal), [GitHub](/docs/guides/github),
[the manifest reference](/docs/reference/manifest), [the CLI reference](/docs/reference/cli).

## Move a test and repeat a failure

Leave ordinary tests alone if all you need is their exit status. To let
the engine choose a next step and compare what happened, use a small
program called an adapter. Adding a flag to a test command is not enough.
For a project with only checks, every **selected** check must be a local
journey to save or replay decisions. Use `--scope feature:profile` to
record `profile-save` while keeping an ordinary command named `profiles`.
That command stays out of the run. A command named `profile-format`
belongs to the feature and must also be a journey. App and change scope
require all checks to be journeys.

Try this from the repository root on Linux with Python 3.10 or later
and the repository's Go toolchain. Use only trusted code and invented
data. The commands run directly on your machine, not in a container.

```sh
work=$(mktemp -d)
go build -o "$work/af" ./engine/cmd/af
mkdir "$work/first"
for file in test_verify.py verify.py adapter.py settings.json; do
    cp "examples/stack-journeys/$file" "$work/first/"
done
cd "$work/first"
python3 -m unittest test_verify
```

Save this as `compare.py`. The first call offers one action. When the
engine chooses it, run the existing test and return both observations.
An assertion failure is evidence. A skipped test or setup error is not.
Keep the test output off standard output, which carries only the JSON.

```python
import json
import sys
import unittest

steps = [{"facts": ["synthetic", "ready"], "offers": ["option-1"]}]
if sys.argv[2:] == ["option-1"]:
    suite = unittest.defaultTestLoader.loadTestsFromName("test_verify")
    result = unittest.TextTestRunner().run(suite)
    if not result.testsRun or result.errors or result.skipped:
        fact, verdict = "unavailable", "blocked"
    elif result.wasSuccessful():
        fact, verdict = "consistent", "pass"
    else:
        fact, verdict = "inconsistent", "fail"
    steps.append({"facts": [fact], "verdict": verdict})
print(json.dumps(steps))
```

Save this as `antifailure.yaml`. The second check uses the example's
profile adapter. It simulates a success message and reads back the
saved setting from SQLite. It does not open a browser.

```yaml
version: 1
name: local-example
checks:
  - name: reports-compare
    command: python3
    args: [compare.py, --af-journey-v1]
    inputs: [compare.py, test_verify.py, verify.py]
  - name: profile-save
    command: python3
    args: [adapter.py, profile, --af-journey-v1]
    inputs: [adapter.py, settings.json]
```

Run `../af test --scope feature:reports` for the existing test and
`../af test --scope app` for both. Both checks should pass. The app run
also lists work it could not do outside Git. It cannot tell you whether
to merge. In a Git checkout,
`../af test` uses the change to decide where to start. A feature selects
an exact name or names starting with that name and a dash.

Now make the app say it saved the setting without writing the row.
Copy only the source and settings, not the cache. Run these commands
one at a time. **Both test commands should exit 8.** The first saves a
failure. The second should say `Path matches` and `Path result: fail`.

```sh
printf '%s\n' '{"persist":false,"observable":true}' > settings.json
mkdir ../second
cp *.py settings.json antifailure.yaml ../second/
../af test --scope feature:profile --save-decisions ../run.json --save-journey ../path.json
cd ../second
../af test --scope feature:profile --replay-journey ../path.json
```

To compare the whole selected run instead, use
`../af test --scope feature:profile --replay-decisions ../run.json`.
To see why it failed, run `../af test --scope feature:profile`.
When the row exists, the engine checks its history. When it is missing,
the engine reloads the profile. Set `observable` to `false` and repeat
the last command. The check now reports blocked (exit 9) because it
cannot read the row.

Keep both files outside the project. Start with new filenames for a
new recording. A matching failure is not a fix.

## Follow a change through several checks

A check can offer the engine a choice after each action. Try the example
in `examples/stack-journeys` with Python 3.10 or later and a build of this
branch. The verifier also needs GNU time at `/usr/bin/time`.
From the repository root on Linux, run

```bash
go build -o /tmp/af ./engine/cmd/af
cd examples/stack-journeys
/tmp/af test
/tmp/af test --scope feature:gateway
/tmp/af test --scope app
/tmp/af ci --report /tmp/orders.md
python3 verify.py /tmp/af /tmp/orders-runs
python3 verify.py /tmp/af /tmp/orders-runs --replay --verbose
```

The gateway and service talk over local HTTP. A worker step copies events
to receipts in SQLite. The other examples use SQLite with simulated clients,
workers and bank replies. The commands run on the host. Only use a host check
with code you trust. Each example creates its own data. No bank account,
cloud account or running application is needed.

In a project of independent journey checks, a changed file such as
`gateway.tf` moves checks like `gateway-orders` ahead of the other checks.
A changed file that matches a check's `inputs` also moves it forward.
If the diff identifies a changed service, the engine follows `depends_on`
to its consumers. It also includes the services they need. For example,
a change to the gateway can move checkout and its stock service ahead
of other checks. These checks run in manifest order.
The engine still runs the other checks because they may use the same data.
A name match says nothing about what the cloud would do with that file.
If a file only matches a broad infrastructure rule, the engine runs all
declared journeys in order. An unrelated file in the same directory can
produce the same plan. The engine needs a task or a check to submit an order.
It cannot infer a checkout from a deadline alone.
App scope uses manifest order. Feature scope selects the named group.

On a fresh local copy, a successful visitor task can lead to more reads.
For example, a task starts at `/guide` and asks for Maps or Places. The
visitor opens Maps. The same menu also shows a Trails link to
`/guide/trails`. If `load.safe_routes` includes `GET /guide/*`, the engine
can check Trails without a step naming it. The default permission for the
whole app does not allow that extra choice. Unsafe routes still take priority.

An explorer or edge case personality tries newly discovered views first.
Other visitors try the views named in the task first. They take turns
within a shared limit of eight extra reads and three seconds. These reads
send no cookies and follow no redirects. A successful HTML reply can
offer one more level of links. A server error stops that branch and appears
in the task's results. These reads do not repeat the task or submit forms.

A check inside a running service can inspect the results of browser tasks.
For example, name the check `order-receipt` and the expected write
`order-created`. In app scope the first word before the dash groups them.
In feature scope the selected feature name groups them. Offer both
`inspect-write` and `inspect-worker` at the start. If every expected write
in the group appeared, the engine checks the worker first. If a write is
missing, it checks storage first. If the database could not answer, it
keeps the normal order. Both inspections still run. A row seen during
several tasks does not prove which request wrote it.

Service checks share the active copy. Keep inspections read only. If a
step sends a retry, use a stable ID for that retry so later calls can read
its result without sending another request. The next run needs a fresh
copy to repeat the experiment.

The last argument `--af-journey-v1` opts a check into this protocol. Use
zero as the expected exit status. The engine
adds action names after the marker. The adapter must rebuild the starting
state, perform those actions in order and print one JSON array. Include
the starting observation and one observation for each action. For example,
the first call for a profile might return

```json
[{"facts":["synthetic","ready"],"offers":["save"]}]
```

The next call adds `save`. Return the same starting observation followed
by what happened. A final observation gives a verdict of `pass`, `fail`
or `blocked` instead of offers. Use `blocked` when evidence is missing.
For the allowed words and selection rules see `engine/internal/check/journey.go`.
A run stops after 64 calls per check or at its timeout. The timeline
counts completed paths separately from the calls that built them.

When more than 64 branches are waiting, the engine follows the first
allowed action for up to eight calls in a row, counting the current call.
If the path still has work, the engine pauses it. It takes turns between
the oldest paused path and a fresh branch, favoring first actions that
have had fewer turns. Other branches stay pending. A run can still reach
its limit before every first action gets a finished path.
The pending count is not a count of all possible endings. After upgrading,
start a new recording because the order can change and older checkpoints
will not be used.

To resume a local host check, list its adapter, settings and synthetic
data in `inputs`. For example, use `inputs: [adapter.py, settings.json]`
for the queue. After an interruption, repeat the same command in the
same checkout. The private check cache holds the paths and observations
of unfinished journeys, including completed siblings. Declare every input
that can affect a result. Use this only for repeatable checks with no
outside state. Each new process checks all earlier observations on its
own path. A difference blocks that path. A saved failure still counts.
The timeline says how many prefixes were restored. Completed paths include
the restored paths. Started calls count only the current invocation.
New checkpoints also retain the synthetic delivery slots. The first
run after upgrading from a checkpoint format that omitted those slots
starts the journey again, including completed siblings.

Each invocation can make 64 new calls. A journey with 73 prefixes needs
two invocations, with nine new calls on the second. At 256 total prefixes
the engine stops with any remaining work marked unexplored. Split a larger
job into smaller checks. A finished journey clears its checkpoint.
Use `--no-cache` for a fresh run. Without inputs or with cache reads off,
every call runs again.

For a project with only local journey checks, use
`af test --scope app --save-decisions ../run.json` to record the paths.
Compare them with `af test --scope app --replay-decisions ../run.json`.
You can also use the same feature scope on both commands. With work
pending, neither command saves a result or claims a match. Repeat the
same command with the same file and attempt count to continue. The
input and cache requirements above still apply. Recording and replay
keep separate checkpoints. A changed recording starts a new comparison.
Use `-o json` to see completed paths, new calls, restored prefixes,
interruptions and pending branches for each journey under `journeys`.

At the 256 call stop, a recording of one local journey can show a split
ID and a part count. Nothing starts automatically. Add
`--journey-part ID:1` to the same recording command to run part one.
Use numbers from one to the part count, in any order. Each part owns up
to 64 waiting branches and their descendants. Repeat its command to
continue. Each part stops at 64 new calls per invocation and 256 total.
If a part hits that stop with branches waiting, use the two IDs it
prints. For example, `--journey-part ID:1/SECOND_ID:2` selects the
second group inside part one. Both stops must match. The engine reads
saved steps but runs only the selected group. The same call limits apply.
There is no third split. Narrow the check by hand if this group stops at
256 calls or a path needs more than 256 steps including the root.

Each selected group inside a part keeps one call marker, one status
record and up to 4 MiB of saved prefix data before JSON wrapping.
The original local recording and all its groups share 64 MiB for saved
data. Before starting each new call, the engine checks for space for a
second copy of the current checkpoint plus 3 MiB for new evidence and
status records. The old copy stays until its replacement is ready.
This can stop a recording before it fills the allowance. The report
shows the bytes used and branches still waiting. It never deletes a
sibling to make room. Try another group with a smaller checkpoint or
narrow the check in a separate recording. Repeating the command clears
unfinished temporary writes in that recording's private directory.
Older recordings in a shared directory count all files there instead.

If a call starts but its result is missing, the engine refuses to repeat it. Check the
copy and storage before starting a separate recording. Other groups
can still run.

Keep the same local cache and declared inputs. Do not run the same part
twice at once. A new call checks its earlier steps on a fresh copy. A
difference stops that part. The report separates the original stop,
the selected part and earlier part failures. Even the last part returns
a nonzero status. Parts never save or compare a full recording.

To reproduce one completed path while other branches are still pending,
select one local journey check. Add a second, new file to the recording
command. Use the same full recording path to pick up an existing checkpoint.

```sh
record=$(mktemp -d)
/tmp/af test --scope feature:profile --save-decisions "$record/run.json" --save-journey "$record/path.json"
/tmp/af test --scope feature:profile --replay-journey "$record/path.json"
```

The first command saves the first completed failure, or the first completed
pass if no path failed. Add `--journey-number 3` to choose the third ending
instead. The selected path must fit in 64 calls, including the root.
An interrupted command or a blocked path does not count. Pending
work still prevents a full recording and a successful exit.

The second command starts at the root (step 0) and follows only that path
on fresh copies. It stops at the first changed observation. A matching
failure still exits 8. This checks one path, not the whole app, and neither
uses nor changes the checkpoint. Use only trusted local adapters with
synthetic data. The file contains action names, fingerprints and the path
result, not the adapter command or its output.

A copied web task can also save one path. Select one local web workflow,
one service journey and all its PostgreSQL delivery checks on the same
service. Block or mock outside calls. Use app scope or a named feature.
The default change scope requires a manifest at the Git root and a change
owned entirely by that service, with no other required checks. Keep the
same baseline and working tree, and save both files outside the repository.

The recording first runs the full selection. It then repeats the chosen
ending on a fresh copy to check its own browser actions, saved data and
delivery results. A replay of the path runs only that choice. A replay of
the full decisions still checks the other choices. Missing evidence prevents
confirmation. The stored recipient check covers local records only.

To require two simultaneous PostgreSQL writers, use a local host adapter
with two permitted actors and end its arguments with
`--af-require-overlap --af-journey-v1`. Set `AF_OVERLAP_PGDIR` to the
absolute path of a private socket directory on the isolated copy. The
observer runs `psql` as `af_observer` on port 5432 in the `postgres`
database. It needs permission to see both sessions and their locks.
Set each writer's `application_name` to `AF_OVERLAP_TAG` followed by a
hyphen and the actor number. At the write barrier, connect once to the
Unix socket at `AF_OVERLAP_PROBE` and wait for it to close before committing.
Repeat this on each call with both turns, including inspection.

The observer checks distinct transactions holding write locks on the same
table. A row conflict needs separate evidence. A serial sample or missing
proof blocks confirmation, even when the replies match. A confirmed double
booking still fails. Single path replay samples again on the selected path.

For a browser task followed by a service journey, both commands start
a fresh app and database. With cache reads on, a passing browser task
and verified expected writes can establish the same starting point.
The service image, browser events and earlier checks must match. Each
saved call runs again in order on this copy. The engine checks each
observation before continuing. A difference stops the journey.
Only use this with isolated services. The engine can check reported
effects, not changes the adapter leaves out.

For example, after 64 calls with nine left, `rebuilt` counts the 64
verified calls and `started` counts the nine new ones. A completed path
counts once, even if it ran on both copies. This does not resume an
outbox inspection or an unverified browser task.

The example verifier records each case and compares two more fresh runs.
Run it again with the same directory to finish interrupted cases. Use
`--replay` to compare a new build with the saved decisions. A repeated
failure counts as a match. A changed observation reports the first differing
decision. Keep the checkout with the record. The record contains file
digests and decisions, so it cannot restore source files by itself.

Use `option-1` through `option-32` for project actions. For example, bind
one slot to an employee checking a balance and another to a customer reading
a receipt. Offer only the actions the current person can take. Built-in
actions have priority, then the numbered slots run in numeric order.
The engine tries shorter paths first. The host examples start each path with a fresh copy.

An observation can include a `state` object with whole numbers from 0 to
65535. Use stable synthetic numbers for `actor`, `permission`, `goal`,
`personality`, `tick`, `pending`, `seed`, `response`, `rule`, `service`,
`job` and `revision`. Use `posts`, `retries` and `rows` for observed counts.
When the same observation includes both `pending` and `unavailable`, set `personality`
before offering both actions. A value of 1 tries a retry first and 2 tries
waiting first. The engine keeps the other choice for comparison. A timeout
alone does not establish that the payment is still pending. Without both
facts the default order is retry, then wait.

A synthetic adapter can let the engine generate the choices instead. Start
with the `synthetic` fact and report a delayed service reply like this
after the first action, with no offers or verdict:

```json
{"facts":["unavailable","pending","simulate-pending"],
 "state":{"actor":1,"goal":2,"pending":1,"permission":1,"personality":2}}
```

Use positive numbers for the actor, goal and pending count. Permission 0
allows only waiting. Permission 1 allows both outcomes, in the order set
by personality 1 or 2 above. The adapter must simulate both outcomes
locally, never send a real request. If the same actor and goal reach this
delay again on one path, the engine stops that path as incomplete.

For a queue with two distinct events, put `--af-expect-once=2` immediately
before `--af-journey-v1` in the check arguments. The engine consumes this
option. On each passing path it requires two saved rows and two downstream
notifications. Report these counts in `rows` and `posts` at the last step.
Include `"rowEvents":[1,2]` and `"postEvents":[1,2]` alongside `state`
in that observation. Assign synthetic slots 1 through the declared count
at the source and preserve them across both effects. Never send real IDs.
The counts and event lists are **adapter-reported evidence**. The engine
checks the supplied lists against the declaration. A false list can pass
and match on replay. For example, the adapter may report both deliveries
even though the worker sent both notifications to the first recipient.
In contrast, a declared database write that the engine queries before and
after checkout provides direct evidence for that write. It establishes
nothing about who received a notification.

To require a separate observation of local delivery, use
`--af-require-delivery --af-expect-once=2 --af-journey-v1` on a host
check. The engine gives each fresh copy an empty file at
`AF_DELIVERY_SINK`. Have the notification consumer write its actual
synthetic slots as a JSON array in this file before it exits. Use
`[1,2]` for two deliveries and `[]` for a completed run with none.
Write in place and wait for the consumer before returning the final
observation. The engine reads the file directly, removes it and records
a count and fingerprint. A missing, empty or malformed file blocks a
pass. A duplicate such as `[1,1]` fails even if the adapter reports
`[1,2]`. The project controls the writer. This checks a local sink and
cannot prove delivery to real recipients or detect a fabricated sink.

The engine checks each list independently. Reordering is allowed, but
replay compares fingerprints in the observed order. A repeated slot, an
unexpected slot or an incorrect final count fails the check. A passing
adapter with missing counts or incomplete identity evidence is blocked.
A blocked inspection can still prove excess effects. Without this option the adapter judges
whether repeated effects are allowed.
Keep the mapping with the adapter. A clock tick
cannot go backwards. The engine compares these values on each rebuilt
prefix, so two identical screens can lead to different checks. Leave
customer identifiers, response bodies and credentials out of observations.

In a mixed project, checks keep their declared order. If a command fails
or lacks evidence, later checks run again even if the cache holds a pass.


An infrastructure edit can select all declared journeys when the diff
does not identify a narrower starting point. In the receipt example a
deadline change starts checkout because the project declares that task.
Remove the workflow and there is no browser submission. Remove the receipt
check and the engine has no retry to select. The Python adapter sends
the retry when selected and reports request, order and receipt counts.
Worker inspection only reads the results. The engine queries the database
directly for the declared order write. To confirm delivery independently,
check the receipt table or the destination against the original events.
A passing adapter can still give an inaccurate account of delivery.

In the CI report, `MustHappen` lists the expected writes by name. A write
can happen even when a later worker check fails. Read the failed path
and counts in the finding. `Invariants` lists rules about bad rows.

A passing journey answers only the checks it ran. The overall report may
still say it could not tell if the change is ready to merge. For example,
outside a Git checkout the engine may be unable to list files for a
repository check. Read the missing evidence in the report before deciding
whether another run can help.

### Follow delivery on the same copy

The receipt example uses a PostgreSQL queue. The order handler commits
synthetic order 37 and adds pending work for that order. A late retry
adds a second item for the same order. The engine runs the declared
service checks in order, so the receipt check can finish recovery before
the delivery check starts.

For a service check that expects exit code 0, add `--af-evidence-v1`
as the last argument only if the checker accepts it. Return 0 for a
confirmed match, 1 for a confirmed mismatch such as a missing order,
and 2 when the records cannot be read. The last case blocks the check.
Use separate checks for presence, uniqueness and contents to tell which
effect changed. A terminal or native app can show the same receipt in
every case. Its outside calls remain unobserved.

A local PostgreSQL project can record direct worker checks on their own.
Select only service checks that follow the outbox or notification view.
Browser decision recording uses the local planner by default. To let a
configured model choose one opening link for the capacity task, set this
on both the save and replay commands:

```sh
export AF_DECISION_LINKS='{"capacity":[{"name":"View seats","path":"/seats"}]}'
```

Use a plain link on the same origin and leave the model cassette unset.
Recording sends the task description and eligible link names to the
model. Replay checks the saved fingerprint against the current approvals
and page without calling the model. Missing or ambiguous links block the
click. The runner checks the result immediately after that one click.
Use a separate workflow for a form or a longer sequence.

A named feature excludes unrelated checks. When its tasks or service
checks use a PostgreSQL copy, the engine rehearses all migrations it
finds for that database. Features share the schema, so the engine cannot
assign individual migration files to a feature. Host-only checks skip
this step. A required rehearsal that is disabled or incomplete leaves
the comparison unverified. Change and app recordings also compare the
selected migration rehearsal.

For a local Docker PostgreSQL copy, end a service check's arguments with
`--af-follow-outbox --af-journey-v1`. Expose a view named
`public.af_delivery_state` with exactly one source row. Return a stable
synthetic integer `slot` from 1 through 65535 and the `pending` and
`delivered` counts for that same slot. Use a test slot, never a customer
identifier. The engine queries the view directly in a read-only
transaction. It calls the service command with `deliver SLOT` for one
pending item, then reads the view again. The command must process one
item and wait for the result. Zero pending items leads to inspection
without another delivery. One delivery is required. A different source,
missing delivery or duplicate fails. An unreadable or ambiguous source,
stalled queue or remaining work after 64 actions blocks the check.

A worker that starts and exits with an error fails the check. The engine
reads the view once more to capture any delivery the worker committed.
A command that cannot start blocks the check.

After an interruption, running `af test --only order-delivery` again on
the same copy starts a new inspection. It can pass if the worker already
committed the notification. The view cannot recover the earlier exit
status. Running `af test --scope app` again can submit the order a second
time. Neither command resumes a journey from its checkpoint.

The decision file stores counts and fingerprints of the slot and the
PostgreSQL view definitions. Replay follows nested views recorded in
the PostgreSQL catalog and compares their definitions even when counts
match. Changes inside functions can escape this comparison. Replay
rebuilds the copy and repeats the decisions. Counts alone cannot prove who received a delivery.
A global count can hide delivery to the wrong recipient. Count only
records for the selected order. The view defines which
queue and consumer the engine observes. Separate Redis probes have no
implicit link to browser orders.

To check a stored notification as well as the counts, replace
`--af-follow-outbox` with `--af-follow-notification`. Use a disposable
copy with one synthetic order and a notification table dedicated to that
order. Keep the same queue view and worker. The engine also reads two
ordinary PostgreSQL tables without row security or inheritance:

- `public.orders(id, recipient)` holds the source order.
- `public.notifications(id, recipient)` holds the notifications. Here
  `id` is the order slot in both tables. Use a nonempty synthetic text
  key for each recipient.

The engine reads the intended recipient before calling the worker.
It checks the entire destination table, so a row for another order
cannot disappear behind a filter. A wrong order or recipient fails
even if the view reports one delivery. Missing keys or unreadable tables
block verification. Count checks still work without these tables.

Replay compares the result of the match, not the recipient keys.
If both keys change together between runs, replay cannot tell.
The project writes both tables. The engine checks their stored rows
directly, not whether a message reached an outside provider or inbox.

Browser discovery records observed outcomes for comparison. A matching
screen and a verified order write can still hide a lost or repeated
receipt. Configure the delivery check to require that evidence. For
example, a worker can publish a final Redis depth in the view alongside
a count of persisted receipts. That depth is a snapshot. The engine
does not monitor Redis or discover the order mapping from that value.
When an adapter reports a missing or duplicate effect with a positive
order row count and offers history inspection, the engine inspects
history. The adapter or a configured requirement determines the verdict.

### Local checkout measurements

At revision `8d9ed8c3`, the checkout benchmark ran Chromium, a local
gateway, PostgreSQL and a separate worker on an Ubuntu VM with two CPUs
and 7.75 GiB of RAM. After warming the build and database caches, each
round saved a change-scoped run and replayed it on a fresh copy. Four
rounds per deadline used 16 copies in total.

| Deadline | Median save plus replay | Median sampled peak per copy | Matching replays |
| --- | --- | --- | --- |
| 1,000 ms | 15.00 s | 303 MiB | 4 passes |
| 15 ms | 15.20 s | 312 MiB | 4 repeated failures |

Startup took about three seconds per copy. The benchmark sampled memory
across the CLI, browser and Docker groups about every 10 ms, including
charged cache. Brief peaks can fall between samples. These figures describe
the local fixture. Production capacity and dollar costs were unmeasured.
