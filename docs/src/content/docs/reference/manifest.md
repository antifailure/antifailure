---
title: Manifest reference
description: Every block in antifailure.yaml, what it does, and what happens when it is wrong.
sidebar:
  order: 2
---

`antifailure.yaml` sits at the repository root. `af init` writes one from what
is already in the repository; nothing regenerates it afterwards, so an edit you
make survives.

The rule worth knowing before reading anything else: an environment can reach
nothing on the network except the hosts listed under `egress`, each in the mode
named. Everything else is refused with a decision you can read.

A manifest declaring `version: 1` keeps working for the whole of version 1 of
Antifailure. Keys are added and existing ones gain new accepted values; a key is
not removed, renamed, or given a different meaning without a major version.
[What is stable](/docs/reference/stability) is the whole commitment, including
what it deliberately does not cover.

## Top level

| Key | Type | What it is |
| --- | --- | --- |
| `version` | int | Schema version. `1` today. |
| `name` | string | The project. Used in environment identifiers. |
| `services` | list | What runs. |
| `database` | block | Where the Postgres comes from. |
| `egress` | block | What the environment may reach. |
| `personas` | list | Users the agents sign in as. |
| `workflows` | list | What the agents do. |
| `terminal_workflows` | list | What the agents do at a command line. |
| `checks` | list | Plain commands, such as a unit suite, a type checker or a linter, whose exit status counts toward the verdict. A project with only checks brings no environment up. |
| `desktop` | block | The application the workflows driving the desktop surface are driven in. |
| `invariants` | list | Statements about the data that must stay true. |
| `insights` | block | The Postgres native checks. |
| `change` | block | Path rules for [change analysis](/docs/concepts/change-analysis), for a layout the built in rules do not predict. |
| `fidelity` | block | The component inventory of what this environment reproduces. |
| `load` | block | Production shaped traffic. |
| `policy` | block | What each class of finding does to the check. |
| `runtime` | block | Where and how long environments run. |
| `infrastructure` | block | Where your infrastructure as code lives, one stack at a time. The one section that describes production rather than the copy. |
| `github` | block | The pull request integration. |
| `chaos` | block | Faults a rehearsal may inject into its own environment, and the recovery it proves. |
| `ui` | block | Adjusts the [inspection of the interface](/docs/concepts/interface), which runs without it. |

## `services`

| Key | Type | Notes |
| --- | --- | --- |
| `name` | string | Required. |
| `kind` | string | `web`, `worker`, or `cron`. A `web` service gets a URL. |
| `path` | string | Directory, for a monorepo. |
| `command` | string | Run this line with `/bin/sh -c` in place of the image's start command. |
| `args` | list | Keep the image's entrypoint and replace its default arguments. For example, `args: [start-single-node]`. Each item is one word. There is no shell, so `$PORT` stays as written. Use either `args` or `command`. |
| `port` | int | What it listens on. `PORT` is set for you. |
| `health_path` | string | Readiness check, default `/`. On a `kind: cron` service with no `command` or `args` it is the route the schedule calls. |
| `optional` | boolean | Default `false`. With `true`, `af up` tries to start the service and keeps going if it fails. `af status` gives the reason. Checks list what did not start. The first web service must start. A required service also needs the services it names in `depends_on` or uses as hosts in its environment settings. |
| `health_timeout` | duration | Default `180s`. |
| `create_if_empty` | string | Creates tables before `migrate` on a database with no user tables. Requires `migrate` and a database. |
| `migrate` | string | Runs to completion before the service starts, with an elevated connection. See below. |
| `schedule` | cron | For `kind: cron`. |
| `method` | string | For a `kind: cron` service that calls a path: `GET`, the default, or `POST`. See [scheduled routes](/docs/guides/webhooks#scheduled-routes). |
| `replicas` | int | How many instances to run, 1 to 10. Both runtimes start this many behind the one name other services resolve. See below. |
| `depends_on` | list | Other services that must start first. |
| `env` | list | Variables this service needs, by name. |
| `resources` | block | `cpu` and `memory`, the size one instance is given. Each is the request and the limit on both runtimes. See below. |
| `build` | block | See below. |

`af init` marks a port it guessed with a comment. On Docker, if the service
doesn't answer, `af up` checks which ports it listens on. If it finds one
clear choice on all addresses, it tries that port for this run. It keeps
the same URL and leaves `PORT` alone. To keep the change, edit `port` and
remove the comment. If the service listens only on `localhost`, set it to
listen on `0.0.0.0`. A port without that comment is yours. If the service
listens somewhere else, `af up` stops and names the port it found.

### Create tables on the first start

Some projects need a starting schema before their first migration can alter a table.
When the project gives one clear command, `af init` can write both steps.

```yaml
services:
  - name: web
    kind: web
    port: 8000
    create_if_empty: python manage.py database create_tables
    migrate: python manage.py db upgrade
```

Before each migration, Antifailure checks the Postgres catalog on the app copy.
One user table in any schema, even a table with no rows, skips creation.
If the check fails or another copy of the setup command holds the lock,
the service stops. Both commands run in the service image with the migration
connection. A failed create step stops the migration. Keep the create command
out of the normal startup script so it runs only through this check.

### What a service is given

Every container the engine starts receives these, whether or not the manifest
mentions them.

| Variable | In the service | In its `migrate` command |
| --- | --- | --- |
| `DATABASE_URL` | The unprivileged connection the application uses. Pooled where the provider has a pool. |  The elevated connection, which may run DDL and is never pooled, because a transaction pooler does not support what a migration needs. |
| `PORT`, `HOST` | The port from the manifest, bound to `0.0.0.0`. | Not set. |
| `AF_ENV_ID` | The environment's identifier. | The same. |
| `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` | The egress sidecar, and the addresses inside the environment that must not go through it. | The same. |

The row that surprises people is the first one. `DATABASE_URL` is one name for
two different connections, and which one a container gets depends on whether it
is the service or the service's migration. That is deliberate: a migration
needs privileges the application must not have, and giving the application a
second variable it should never read is a worse answer than giving each
container exactly the connection it is allowed to use.

The program a `migrate` command runs has to exist in the service's image,
because the command runs inside it. A generated image holds the language
runtime and the project's own packages and nothing else: no `psql`, no Supabase
CLI, no Flyway. `af up` and `af doctor` read the command before anything is
built and refuse one that names such a program, with `AF-BLD-013`, the program
and the three ways out: a Dockerfile that installs it, `build.image` pointing at
an image that has it, or no `migrate` at all. `af init` writes none for a
command it finds that the generated image cannot run, and says why in a comment
above `services:`. A prebuilt image cannot be inspected and is never refused.

The consequence for an image author: a migration entry point should read
`DATABASE_URL` and expect to be able to run DDL with it. An image built for a
deployment that names two connections explicitly needs to accept
`DATABASE_URL` as well, or it cannot run inside a preview at all.

`AF_ENV_ID` is set only for a container the engine created. A script that seeds
accounts, or does anything else that would be dangerous against production, can
refuse to run when it is absent.

```
AF-RUN-042 Service web depends on cache, but antifailure.yaml has no service with that name.
AF-RUN-041 The services depend on each other in a cycle: web -> worker -> web
```

A cycle has no order that can start, so it is refused rather than resolved
arbitrarily.

### `replicas`

```yaml
services:
  - name: roller
    kind: worker
    replicas: 3
```

Three containers, or three pods, behind the one name every other service
resolves. Requests and lookups spread across them.

This is not a scale knob. An environment is a copy of production on one
machine, and nobody needs three copies of a worker for throughput there. What
more than one instance buys is a class of bug that cannot be reproduced at one
and is expensive in production:

- a nightly job with no leader election, which sends its email once per
  instance
- a queue consumer that reads a row and then claims it, so two instances
  process the same piece of work
- a session, a cache or a rate limiter held in one process's memory, which the
  next request does not reach
- a migration that is safe against one writer and not against three

Every one of those passes at one instance. That is the point: a service that
runs one container whatever the manifest says reports a green run to somebody
who wrote `replicas: 3` precisely because they suspected one of these, and the
green run reads as the bug being absent.

The migration runs once for the service, not once per instance. The ingress is
one forwarder for the service, not one per instance. Readiness waits for every
instance, so a service reported ready is not one that is two thirds up.

`af status` names the count when it is more than one, and the fidelity report
says how many instances are running against how many were asked for.

The bound is 1 to 10, and a `cron` service may not ask for more than one: every
instance runs the schedule, so three instances send the nightly email three
times, which is a bug to reproduce inside a service rather than the meaning of
a manifest key.

### `resources`

```yaml
services:
  - name: clickhouse
    kind: worker
    resources:
      cpu: "2"
      memory: 4Gi
```

The size ONE instance is given. A service asking for `replicas: 3` and `2` of
CPU asks the machine for six cores, not two.

`cpu` is a number of cores, or thousandths with an `m`: `2`, `0.5`, `500m`.
`memory` needs a unit: `512Mi`, `2Gi`. `Mi` and `Gi` are powers of two, `M` and
`G` powers of ten, which is what those suffixes mean in a Deployment and what
somebody copying a value out of one expects. A bare `memory: 512` is refused,
because Kubernetes reads it as 512 bytes and nobody who writes it means that.

**Each value is the request AND the limit**, not a request with a larger limit
behind it. On Kubernetes that is the Guaranteed quality of service class. The
familiar shape, a small request under a large limit, is where a node gets
oversubscribed: every container is placed against its request and then grows
into its limit, so a machine that fits ten environments on paper runs eleven
and the eleventh takes memory from the others. The symptom is a workflow that
reads as flaky, and a twin whose failures belong to the machine rather than to
the change under test is worth less than no twin. One number also means
environments per node is a division rather than a guess.

On the local runtime there is no scheduler to reserve anything, so the value is
the daemon's own cpu and memory constraint: the container gets that share under
contention and no more, and one over its memory cap is killed rather than
allowed to take the machine down with it.

Omitting a key leaves that dimension uncapped, which is what every service had
before the key was honoured, so an existing manifest produces the identical
container and the identical Deployment it did before. The two keys are
independent: a service may cap CPU alone, memory alone, or neither.

**A size the runtime cannot place is refused before anything is created**, with
**AF-RUN-047** naming the shortfall. Without that, a request larger than any
node is accepted by the API server, the pod sits `Pending` with an event nobody
is watching, and `af up` waits out its readiness timeout and reports a service
that did not start, which reads as a slow cluster. On a cluster the check is
against allocatable minus what the pods already there requested, so a full
cluster refuses rather than accepts. It is a necessary condition and not a
sufficient one: it refuses the sets for which no placement exists, and leaves
bin packing to the scheduler.

A service's `migrate` command runs under the same cap as the service. It does
not double what the environment asks the machine for, because the migration
finishes before the service starts. A migration that needs more memory than the
service it belongs to is a case this key cannot express today.

`af status` reports the size the runtime ACTUALLY applied, read back off the
running pod or the daemon's record of the container rather than echoed from
the manifest. A runtime that accepts a cap and emits none would otherwise
report exactly what a correct one reports.

### `build`

| Key | Notes |
| --- | --- |
| `strategy` | `auto` (default), `dockerfile`, `buildpack`, or `image`. |
| `dockerfile` | Path, when it is not `./Dockerfile`. |
| `context` | Build context directory, relative to the repository root. Defaults to the root, so a service can copy from a shared package. |
| `target` | A stage in a multi stage Dockerfile. |
| `image` | A prebuilt image, instead of building. |
| `args` | Build arguments. |
| `allow_hosts` | What the build needs to reach, recorded and not enforced in this release. |

### `env`

```yaml
    env:
      - name: ROOT_URL
        public_url: true
      - name: STRIPE_SECRET_KEY
        sandbox: true
      - name: LOG_LEVEL
        value: debug
      - name: DATABASE_URL
        from: PROD_DATABASE_URL
      - name: REDIS_URL
        scope: service
```

Choose one of `value`, `from` or `public_url: true`. With none of these,
the engine looks up a secret by the variable's own name. An explicit
`value: ""` sets the variable to an empty string and skips the secret lookup.

Use `public_url: true` for a web service that needs its own address at startup.
After the runtime publishes the service, `ROOT_URL` in this example gets the
address a person opens, such as `http://127.0.0.1:42103`, without a trailing
slash. On Kubernetes this requires an ingress domain. Each service gets its
own address. This setting cannot be scoped or used for a sandbox credential.

`af init` recognizes local and example addresses in Compose and example
environment files. It leaves real public hosts alone. When a published image
matches the project and port, the build keeps its Compose dependencies and
plain settings. Check the service and port if setup reports a mismatch.

`sandbox: true` marks a variable that must hold a
sandbox credential and never a live one, which is checked before anything
starts. `from` is the name the value is stored under when that differs from the
name the service reads: the value above is looked up as `PROD_DATABASE_URL` and
arrives as `DATABASE_URL`.

`scope: service` makes the value this service's own. It is looked up under the
service's name in capitals, two underscores, then the variable, so the `storage`
service's `REDIS_URL` is stored as `STORAGE__REDIS_URL` and no other service
receives it. Leave `scope` out for a value that every service declaring the name
shares.

Two services can need different values for one name, and a published stack does:
Supabase's `storage` and `supavisor` both read `DATABASE_URL` with a different
connection string in each. Both are credentials, so neither can be a literal
here. Without a scope the two are one lookup and both services receive one of
the two values. A sandbox credential cannot be scoped, because the proxy holds
one value per credential for the whole environment and substitutes it whichever
service sent the request, so a per service value is refused with AF-SEC-007
rather than resolved to whichever was seen first.

A service receives what it declares and nothing else. The engine's own
environment is not passed through, or a preview would inherit whatever is
exported on the laptop that started it.

## Select one visible control

Use `control` in a desktop or mobile entry under `workflows`, or in
`terminal_workflows` for a numbered menu. Name each choice separately
so you can run it with `--only`. Each task starts a fresh launch.

If you used `platform_goals`, move each entry to the corresponding list
above and add a description. Keep the control and every existing check.
For a terminal menu, keep the command and arguments and omit the surface.
An advisory menu now needs an `expect` result. Save fresh decisions after
adding that check.

```yaml
terminal_workflows:
  - name: reader-contents
    description: Open the book and check the chapter list.
    command: ./reader
    control: Contents
    expect: ['"Chapter list"']
```

A terminal task requires a command and an expectation. Omit `input`.
The driver reads the numbered menu on a fresh screen and sends the
single digit beside the approved label. For example, it sends 3 for
`3. Contents`. Repeated keys or a missing or ambiguous label prevent
selection. If the opening screen shows text listed in `never`, the
check fails before sending a menu key. Without further permission, the driver sends no more keys.

To try separate opening choices, use `control: Pickup` and
`alternative_controls: [Delivery]` with the same `expect` for both.
The driver starts the program once per label, in the order listed, and
reads the current digit each time. Every approved label must appear
exactly once on each opening menu. Only new output counts toward success.
Choose up to seven extra labels. Omit `input` and `follow_controls`.
All choices share the time budget. Restarting a program does not reset
its files. Use only disposable programs that are safe to run repeatedly.
Replay stops before input if the screen changes.

If Delivery opens another menu, add
`nested_controls: {Delivery: [Standard, Express]}`.
With Pickup first, the three paths are Pickup, Delivery then Standard,
and Delivery then Express. Each starts a new process and service copy.
Only one opening label may have a second menu. Allow up to eight paths
in total. Replay marks a changed path as changed and later paths as
not run. Run again without replay to check all paths after a repair.

Chromium and Electron can also try approved opening buttons in separate
browser sessions or profiles. A new client does not reset the server.
For any platform, the engine must confirm there is no service or verify
a fresh copy for each choice. Unknown setups block the check.
For one disposable local web service with all state in a single synthetic
file, use the following setup. Use the Go `choicecopy.File` handler,
set `database.provider: none` and add `{name: AF_CHOICE_COPIES, value: local-v1}`
to the service's `env`. Do not share it with other clients or background
writers. The handler must read and write only the file it receives.
The CLI requires a service. Only a standalone runner job can explicitly
declare no service. To check what the app saved as well as what it showed,
use `choicecopy.CheckedFile`. Its callback compares the saved bytes with
the approved opening label, not a second menu label. A mismatch fails
the check. Unreadable evidence blocks a pass.

For exactly two opening choices, an adapted local service can instead use
`choicecopy.Postgres` with `AF_CHOICE_COPIES=postgres-v1`. It requires a
disposable Docker PostgreSQL cluster with one primary store, no source URL
and an idle synthetic `af_choice_seed` database. The service must provide
its own snapshot and saved-result checks. The CLI does not prepare that
template or adapt an existing application. Nested menus are not supported
by this adapter. Discard the cluster after the run.

To follow menus in the same process, add `follow_controls: [Index, History]`
beside `control: Contents`. This is a set of permitted labels, not a script.
If the next screen offers History and the one after that offers Index,
the driver follows them in that order, using the digit on each new screen.
It stops when the expected text appears or a forbidden message appears.
It blocks rather than guessing if a menu offers no permitted label,
more than one, or repeated digits. Each label may be used once, with
at most 32 further choices within the task budget. Use `input` instead
for a fixed sequence of keys.

Use a local emulator and Appium for an Android run.

For `desktop`, `ios` or `android`, omit `command`. Declare the desktop
or mobile app and a test persona as for a written task. Each launch
looks for one matching button in the accessibility tree. Keep one
graphical surface per manifest. The driver opens the configured app
on the host or test device. The local service copy is fresh on replay.
Reset any persistent device or desktop data in the test fixture.

Desktop and mobile observations are advisory unless you supply an
`expect` list. Missing tools leave coverage blocked. Replay identifies an
unavailable Appium server before launching a phone session. A written
task that starts with an explicit button instruction also blocks if
the runner cannot identify a unique opening action. Once the runner
performs the action, a missing required result fails the task. Use
`af test --save-decisions ../run.json` and
`af test --replay-decisions ../run.json` to compare the choices and
observed results. Platform events use fingerprints in the shared
decision file. A changed observation and a failed expectation appear
separately in the comparison and app verdict.

A receipt already on screen can satisfy the expectation after a click.
Rewriting the same words and leaving them alone can give the same
recording. To verify a new order, add an expected write that selects
the order and the columns you need to compare.

Keep local reports private. Local `af test` output, including JSON, can
quote the full terminal or app screen and show commands for debugging.
With `CI=true`, the GitHub check, job log, step summary, pull request
comment and shared report JSON omit platform screen details. They keep
task names, verdicts and a general reason. Use task names that are safe
to share. Saved platform decisions compare fingerprints of the opening
choice and result. A new recording can identify the configured goal
number and the stage where replay first differs.

Desktop and mobile apps can make calls outside the local proxy. The
record sets `platformCallsUnobserved` when the engine cannot observe those
calls. Replay compares observed UI decisions and any measured
service evidence. It cannot confirm the app's outside calls. Required
checks without evidence stay blocked. A proxy log error still prevents
saving the run.

## `terminal_workflows`

What the agents do at a command line, run inside the same `af test` and counted
in the same verdict as `workflows`. Its own list rather than a `surface` key on
`workflows`, because the two share the sentence and nothing else: a browser
workflow needs a persona to sign in as and a path to start at, and a terminal
workflow needs a program and, when the program draws a screen, the size of it.

| Key | Type | Notes |
| --- | --- | --- |
| `name` | string | Required. What the report calls it and what `--only` selects. Unique across this list and `workflows` together. |
| `description` | string | Required. What a person would do and what proves it happened. |
| `control` | string | Choose one numbered menu entry by label. Omit `input`. |
| `command` | string | Required. The program to run. Never through a shell. |
| `args` | list | Its arguments, one per entry, passed as written. |
| `input` | list | What a person types. Lines without `screen`, keystrokes with it. |
| `expect` | list | Required, at least one. What the terminal must show. |
| `never` | list | What the terminal must never show, matched as a string. Declaring any keeps a program watched until it exits or its budget is spent. |
| `screen` | block | `rows` and `cols`. Its presence says the program draws a screen and gives it a pseudo terminal. |
| `cwd` | string | Where to run it, relative to the manifest. |
| `budget` | block | `duration` only. Thirty seconds by default. |

[Terminal workflows](/docs/guides/terminal) is the guide, including the key
names, what a screen changes, and why an expectation the workflow types itself
is refused.

A `workflows` entry names what it drives with
[`surface`](/docs/guides/workflows), one of `web`, `terminal`, `desktop`, `ios`
or `android`, defaulting to `web`. All five may be written; a build refuses the
ones it carries no driver for, by name.

## `checks`

Plain commands whose exit status counts toward the verdict: a unit suite, a
type checker, a linter. Each one runs as a program, never through a shell, and
passes when it exits with its `expect_exit`. Checks run in `af test` and
`af ci` after the workflows, one at a time, in the order they are declared. A
manifest with only checks brings no environment up.

| Key | Type | Notes |
| --- | --- | --- |
| `name` | string | Required. Unique across `checks`, `workflows` and `terminal_workflows`, because `--only` selects by it. |
| `description` | string | What the check proves, in words a reader of the report can use. |
| `command` | string | Required. The program, with no arguments in it. A command line is refused. |
| `args` | list | Its arguments, one per entry, passed as written. |
| `cwd` | string | Where it runs, relative to the manifest, without a `..` segment. |
| `service` | string | A web or worker service whose container runs the command. Local Docker runtime only. |
| `image` | string | A container image, such as `python:3.13`, that the command runs in. Not together with `service` or `env`. See below. |
| `timeout` | string | Above zero and at most `2h`. Default `10m`. A check that runs past it is `fail`. |
| `expect_exit` | integer | The status that counts as a pass. Default `0`. |
| `inputs` | list | Globs, relative to the manifest, of the files the result depends on. Declaring them makes the result cacheable. A glob that matches nothing blocks the check. |

The guide, [Antifailure for a CLI or library](/docs/guides/cli-or-library),
covers the verdicts, the cache and the rules for `inputs`. The guide
[Testing a background worker](/docs/guides/background-workers) shows a check
that runs inside a worker's container.

### What a check can reach

The environment handed to a check, to a terminal workflow's program and to a
desktop application is filtered: it holds the names a toolchain needs to run and
none of the engine's credentials, and a check that names a credential in `env`
is blocked. That is not a sandbox. These programs run as the same user as the
engine, on the same machine, so on Linux they can read the engine's own
environment through `/proc`, and on any system they can read the user's files.
A check that sets `service` runs inside that service's container instead.

A check that sets `image` runs in its own container. It gets a copy of the files
git tracks. Outside CI it also gets new files that git does not ignore. The
copy leaves out `.git`, `.antifailure`, `.env` files and local credentials such
as `.npmrc`. Keep secrets out of source files and the image itself.

Package setup can reach the public npm, Yarn, Python and Go registries. For
example, a check with `command: go` and `image: golang:1.25` downloads the
modules in a project with a `go.sum` file unless it uses vendored packages.
Tests then run under your egress rules. They have no Docker socket and get
`DATABASE_URL` from the local copy of the database. The check runs afresh even
when its `inputs` match a previous run.

This needs a running local Docker environment with an isolated bridge and a
service that uses the local database address Antifailure supplied. If only a
remote branch or a service override is available, the check is blocked.
`af init` writes `image` for web projects with a Node lockfile or declared pytest
dependencies.

A pull request from an untrusted fork must not run host checks or terminal
workflows while secrets are present: `fork_policy: label`, the default, holds
every fork pull request until a maintainer reads it and adds the label, and the
policy is read from the base branch, not from the pull request.

### `check_failed`

The [`policy`](#policy) key that decides what a failing check does. It defaults
to `fail`, and takes `ignore`, `warn` or `fail`. A check that timed out is a
failure. One that could not start or that ran no tests is `blocked`, and
`unevaluated` decides what that does. If every check is blocked and there are no
`workflows`, `workflows_unverified` decides too. A command that ends by
saying it could not reach Docker is `blocked` only when `af` cannot reach Docker
either. Otherwise, and when it reports anything after that, it is a failure.

## `desktop`

Which application the workflows driving the desktop surface are driven in,
declared once because a manifest describes one product. It is what `base_url`
is to a browser run: the workflows say what to do and this says what to do it
to. A workflow with `surface: desktop` and no block here is refused, and so is
a block here that no workflow drives.

| Key | Type | Notes |
| --- | --- | --- |
| `kind` | string | Required. `electron` or `macos`, which decides which accessibility tree is read. Stated rather than guessed from the path. |
| `application` | string | Required. The Electron binary, or the `.app` bundle for a native application. Relative to the directory holding the manifest. |
| `args` | list | Its arguments, one per entry, passed as written and never through a shell. |
| `process` | string | What macOS calls the running application when that is not the bundle's name. Native only, and refused on `electron`. Defaults to the bundle's name without `.app`. |

[Desktop workflows](/docs/guides/desktop) is the guide, including what a
native application needs granted, why signing in is a workflow, and what the
report carries instead of video.

## `database`

| Key | Notes |
| --- | --- |
| `provider` | `docker` (default), `neon`, `supabase`, `dblab`, `pgurl`, `xata`, `aurora`, `cloudsql`, `azurepg`, `rds`, or `none`. `aurora`, `cloudsql`, `azurepg` and `rds` require the enterprise cloud provider entitlement; a community build names them and refuses them. `none` is for an app without a Postgres database, such as one that keeps its data in SQLite: no database is started, and the database checks don't run. For `xata`, `project` is `<organization>/<project>`. |
| `version` | Postgres major, 14 through 18, default 17. Match it to production: a golden on a different major is an environment running a Postgres your application does not. |
| `url_env` | The variable services receive the connection string in. |
| `source_url_env` | Names the variable holding production's read only URL. |
| `masking_rules` | Path to the rules, default `masking.yaml`. |
| `seed` | A command run against a fresh golden candidate. |
| `project` | For a hosted provider, its project identifier. `pgurl` has none and refuses one. |
| `api_key_env` | Names the variable holding that provider's API key. For `pgurl` it names the connection string of the server the goldens and branches live on, which is the credential in that case. |
| `max_branches` | The plan's concurrent branch limit. |
| `golden` | `schedule`, `max_age`, `retain`, `storage`, `storage_url`. |
| `subset` | See below. |
| `migrations` | See below. For a project that applies its own directory of SQL files. |
| `volume` | See below. The committed record of what production holds. |

### `volume`

```yaml
  volume:
    profile: .antifailure/volume.json
    max_age: 720h
```

The denominator. Without it a fidelity report can say a branch holds twelve
tables over a hundred thousand rows and has nothing to compare that against, so
a golden built from a staging database with two hundred rows in it reports as
reproducing a production holding four billion, in the same words and with the
same verdict as a full copy.

`af volume record` writes the profile from the database `source_url_env` names.
It reads no row: row counts, table and index sizes, partition counts and how
much sits in the largest partition, and the cardinality of every column
anything joins on, all of it from `pg_class`, `pg_stats` and the partition
catalogs. That is why a read only role on a replica is enough, and why the
result is safe to commit, which it has to be: the check running on a pull
request cannot reach production.

With a profile, the database dimension states the fraction per table, and the
migration rehearsal states what a lock it measured would cost at production's
row counts, labelled as an extrapolation rather than printed as a second
measurement.

`max_age` defaults to `720h`, thirty days. A profile older than that is refused
rather than quoted, the same way a stale golden is refused rather than
branched: a stale denominator is not a smaller number, it is an unknown one.
Thirty days rather than the golden's seven because a profile is the shape of
the data rather than the data, and it moves at the rate a business grows.

### `migrations`

```yaml
  migrations:
    dir: web/packages/db/migrations
    format: sql
    table: schema_migrations
```

The migration rehearsal recognises Prisma, the Supabase CLI, Drizzle, Flyway,
Rails, Django, Alembic and Knex from their marker files, and a directory of
numbered `.sql` files from the files themselves. A project that applies such a
directory with a script of its own, `node migrate.mjs` say, has no marker to
recognise, and without this block the rehearsal has to find the directory by
searching the tree. Declaring it removes the search: the files in `dir` are
replayed in filename order, each statement timed, and nothing is inferred.

`table` names the ledger the script records applied files in, so the pending
set against a branch is computed the way the script computes it. A file counts
as applied when its name, its stem or its leading number appears in the
table's `name`, `version`, `filename`, `migration`, `version_id` or `id` column.
Left unset, `schema_migrations`, `migrations` and the tables of goose, sqlx,
sql-migrate and node-pg-migrate are tried, and a branch with none of them is
reported as one where every file is pending. `format` has one value, `sql`,
and it is the default.

### `subset`

```yaml
  subset:
    enabled: true
    seed_table: organizations
    seed_where: "created_at > now() - interval '90 days'"
    max_rows: 100000
    follow_dependents: 2
    virtual_relationships:
      - from: events.actor_id
        to: users.id
```

A production shaped slice rather than the whole database. `virtual_relationships`
is for joins your schema does not declare as foreign keys, which are the ones a
subset silently breaks.

## `datastores`

Every store the environment holds, and what is done about each one's contents.

```yaml
datastores:
  - name: events
    engine: clickhouse
    stance: golden

  - name: cache
    engine: redis
    stance: empty
    because: a cache is rebuilt from the primary and a copy would be noise

  - name: search
    engine: elasticsearch
    stance: derived
    from: primary
    rebuild:
      service: api
      command: bin/reindex --all

  - name: bus
    engine: kafka
    stance: topics_only
    topics:
      - name: events
        partitions: 12
        consumer_groups: [ingest, enrich]
      - name: alerts
```

| Key | Notes |
| --- | --- |
| `name` | Unique, and usable as a hostname. `primary` is reserved. |
| `engine` | What the store runs: `postgres`, `clickhouse`, `redis`, `kafka`, `elasticsearch` and so on. Open rather than a fixed list. |
| `provider` | Which implementation provides the engine, where more than one can. |
| `stance` | Required. See below. |
| `because` | Why that stance was chosen, carried into the fidelity report as written. Required for `empty`. |
| `from` | The store a `derived` one is rebuilt from. Required for `derived` and refused for the rest. |
| `rebuild` | The `service` whose image the rebuild command runs in and the `command` itself. Required for `derived` and refused for the rest. |
| `topics` | Each topic's `name`, its `partitions` and the `consumer_groups` created against it. Required for `topics_only` and refused for the rest. |
| `source_url_env` | The NAME of the variable holding this store's production connection string, which a `golden` is copied from and which the cross store check reads the schema from. Never the connection string itself, which is refused. Omitted, the golden holds no rows and every refresh says so. |

A store whose stance is not `golden` is started by a **service of its own
name**, which is how every compose file in the world already declares a cache
or a broker, and the datastore entry says what happens to its contents. The
engine provides the container for a `golden` and for nothing else, so a store
declared `empty`, `derived` or `topics_only` with no service of its name and no
`provider` is refused: it is a manifest asking the environment to hold a store
while nothing starts one.

The `database` block above is not replaced and does not move. It normalizes
into the entry named `primary`, so a manifest that declares only `database:`
already has a datastores list and never has to write one, and every later part
of the engine reads one list rather than a struct and a list.

### The stances

| Stance | What happens |
| --- | --- |
| `golden` | A masked, verified copy that environments branch from, which is what `database:` has always meant. |
| `empty` | The store starts with nothing in it, on purpose, and `because` says why. |
| `derived` | The store is rebuilt from the one named in `from`, once that one is ready. |
| `topics_only` | Topics and consumer groups are created, with no messages. |

**There is no default, and a datastore that declares no stance is refused.**
That refusal is the point of the key. Not every store should be cloned: a cache
is correct to start empty and copying one would be copying noise and calling it
fidelity, and a broker usually wants topics rather than a replay of production
traffic. So the right answer differs per store and only the person writing the
manifest knows it.

What a default would do instead is choose silently, once per manifest. An
analytics product's twin held a masked Postgres and zero events, because the
events live in ClickHouse and ClickHouse came up empty; nobody decided that,
every query path that mattered was tested against a store with nothing in it,
and the run went green. `empty` is a legitimate answer. An invisible `empty` is
not, which is why it is written down and why `because` is required with it.

### What this build does with them

**A ClickHouse declared `golden` is refreshed, masked, verified and branched**,
beside the primary database and by the same commands. `af golden refresh` makes
a golden of every store the manifest declares as well as of the database, and
`af up` branches each of them into the environment. The masking rules are one
`masking.yaml` for the whole twin, so a rule about `distinct_id` covers the
column wherever it is and one customer masks to one fake customer in both
stores; the verification scanner reads the second store back with the same
detectors, and a golden that fails it is never published and can never be
branched.

**An `empty` store is its own service's container and nothing else.** That is
already the state the stance asks for: a cache that came up empty is correct,
and copying one would be copying noise and calling it fidelity. What `af up`
adds is that it says so, with the declared reason attached, and the fidelity
report says it again afterwards. What is refused is a store declared `empty`
that nothing in the manifest starts.

**A `derived` store is rebuilt by its own `rebuild.command`,** run to
completion inside the environment once every service is up, in the image and
with the variables of `rebuild.service`. A non-zero exit fails the environment
rather than leaving an index nobody built. This is the point of the stance: a
search index cloned from production is stale against the branch the moment the
branch is masked, because the documents in it name people who do not exist in
the twin's Postgres, and an index built from the branch cannot be stale against
it.

**A `topics_only` store is created with the topics and consumer groups it
declares, and no messages.** The commands are the broker's own, run in the
broker's own image, and the job waits for the broker to answer a metadata
request before it uses it. The three things a consumer needs, and none of them
exists in an empty broker: the topic, because subscribing to a name that is not
there reads nothing and reports nothing; the partition count, because ordering
is per partition and a group with more members than partitions leaves members
idle; and the group, because a consumer joining a group nobody created reads
from the END and silently skips everything the twin's own producers wrote
before it started. This build creates topics for `kafka`. A broker running
anything else is REFUSED by name rather than started with nothing in it, which
would be the `empty` stance under a different word.

A store whose engine this build cannot mask is REFUSED rather than published
unmasked.

Every one of the four appears in the [component
inventory](/docs/concepts/inventory) as a distinct position rather than as an
absence. `empty`, `derived` and `topics_only` are reported `substituted`, which
counts against the score, because none of the three is production's data and
the whole argument for them is that it should not be. The declared `because` is
carried through as written, and a store with no reason declared says so.

### Checking that one person is one person in both stores

The paragraph above says one customer masks to one fake customer in both
stores. `af mask crossstore` is what checks it rather than asserting it:

```
af mask crossstore
```

It reads each declared store's catalog through the variable its
`source_url_env` names, assigns the one `masking.yaml` to all of them, finds
every identifier that appears in more than one store, masks probe values
through each side, and reports the share that come out identical.

**It reads catalogs and no rows**, which is why it is safe to point at
production: the probe values are its own, so what it needs from a store is the
schema. `rows_read` is a field of the report rather than a promise on this
page, and a live test reads the ClickHouse server's own `system.query_log` back
and fails if any statement the check sent selected from a data table. See
[masking](/docs/concepts/masking) for what it finds.

Every store it could not read is named with the reason, a store that names no
`source_url_env` is named as never read at all, and a run that reached one store
says it proved nothing rather than reporting a hundred percent of one. A pair
that disagreed and a store that was never opened carry different exit codes,
because one is a statement about your data and the other is a statement about
what could be reached.

**The fidelity report reads the branch**, not the declaration. A store declared
`golden` that this environment branched is reported the way the primary
database is, with its golden, its attestation, its tables and its rows; one the
environment has not branched is `absent`, and the report names those same four
things as the ones it does not have. Until that was true the dimension was
built from the manifest alone, so it said `absent` about a store holding a
masked, verified copy of production, which understated a twin rather than
overstating one and was still an instrument saying something untrue about what
it could see.

What the report still cannot tell you about a branched store is whether what it
holds is what production holds. Nothing here records a second store's
production row counts, so that half is reported as an unknown with the reason
named rather than as a copy of production, which is the same rule
`database.volume` applies to the primary.

### Reaching a store from a service

Every service is given `AF_DATASTORE_<NAME>_URL` for each store the environment
provides, and the store answers to its own name on the environment's network:
an application already configured to talk to a ClickHouse called `events` finds
it at `events` with nothing changed.

A store the environment provides is not also started as a service. A manifest
that declares a datastore called `events` and a service called `events` is
declaring one thing twice, the service being how the store used to be started
and the datastore being what it holds, so the service is skipped and the run
says so. Without that there would be two ClickHouses on one network under one
name, and half the application's queries would go to the empty one.

The interface an implementation has to satisfy is `provider.Datastore`, and the
suite that decides whether one of them is finished is
`conformance.RunDatastore`.

## `egress`

| Key | Notes |
| --- | --- |
| `default` | Any mode: `block` (default), `allow`, `capture`, `mock`, `sandbox` or `synth`. `emulate` is refused here, because it answers from an emulator named on the rule and a default names no rule. |
| `allow_ipv6` | Off by default. |
| `rules` | See [egress](/docs/concepts/egress). |

## `policy`

Which findings fail the check, which only warn, and which are dropped. Every
key takes `ignore`, `warn` or `fail`, and a value outside those three is
refused at the line rather than treated as the weakest one.

| Key | Default | The finding |
| --- | --- | --- |
| `migration_lock.warn_ms` | `500` | Report a lock held at least this long. |
| `migration_lock.fail_ms` | `2000` | Fail on a lock held at least this long. Must not be below `warn_ms`. |
| `migration_failed` | `fail` | The migrations did not apply to a branch of the golden. |
| `migration_rewrite` | `warn` | Postgres rewrote a table. |
| `rolling_compatibility` | `fail` | The previous release breaks on the migrated database. A workflow counts only when it passes without the migrations. If nobody could check, the report says so as a warning. `ignore` drops both. |
| `migration_lint` | `warn` | Any of the eighteen migration lint rules. |
| `plan_regression` | `warn` | A query plan got worse. |
| `query_regression` | `warn` | A statement runs more often or slower than the baseline. |
| `load_regression` | `warn` | A threshold from the `load` block was exceeded. |
| `egress_surprise` | `fail` | The environment reached for a host the manifest does not mention. |
| `masking` | `fail` | The branch read back with data that still parses as real. |
| `cleanup` | `fail` | Teardown left a resource behind. |
| `workflows_unverified` | `fail` | No workflow reached a verdict about the application, because every one was blocked or unverified or because none was declared. |
| `coverage` | `level: warn`, no `min_ratio` | How the route coverage report counts against the check. It only ever raises a finding when `min_ratio` is set and the share of routes the run exercised is below it. Without `min_ratio` the report is shown and nothing fails. |
| `check_failed` | `fail` | A check exited with a status other than its `expect_exit`. A check that could not run is blocked and is never counted here. One that timed out is a failure and is counted. |
| `unevaluated` | `fail` | An invariant that could not be evaluated, a check that could not run, or a task whose last step was blocked by a browser dialog counts against the change at this level. |
| `must_happen` | `warn` | An invariant with `must_happen` never returned a new row, so the run never did what it says. This is about how far the run got, not about the change. |
| `invariant_healed` | `warn` | An invariant was broken for a while during the workflows and held again after them. One with `always` fails instead, whatever this says. |
| `review` | `warn` | The static code reviewer flagged a correctness defect in the lines the change adds and removes. Advisory by default because the reviewer is model backed; runs only when a model key is configured. |
| `chaos_failure` | `fail` | A fault's recovery was wrong: a commit the client was told was committed is gone, a row is present that no client wrote, a replay stopped short, a heap and an index disagree, or one of this project's own `invariants` held before the fault and does not hold after the recovery. |
| `chaos_unverified` | `warn` | A fault run could not establish what it set out to: nothing crashed, no replay is recorded, the control file would not parse, `amcheck` is absent, an invariant could not be asked, or an invariant was already violated before the fault so nothing after it is attributable to the fault. A separate key because a check that found a problem and a check that could not look are different facts. |
| `ui` | `fail` | A defect in the interface on a page the change reaches. One on a page it does not reach is a warning at most, and so is anything smaller than a defect. |
| `service_crash` | `fail` | A service ended by itself, ran out of memory or logged a crash while the environment was in use. One the base branch has as well is a warning at most. See [Crashes](/docs/concepts/crashes). |

See [verdicts](/docs/concepts/verdicts) for what each level does to the run
and to the exit code.
## `chaos`

The whole block is in [Fault injection and crash
recovery](/docs/guides/chaos), including the seven fault kinds and what each
one refuses. The shape:

| Key | Default | What it is |
| --- | --- | --- |
| `enabled` | `false` | Whether anything is broken on purpose. |
| `faults` | none | The faults, injected in the order they are written, one at a time, each undone before the next begins. |
| `crash_recovery` | on | The durability proof run around a fault aimed at the database. |

A fault reaches the containers this environment created and nothing else. The
target resolves from the labels the runtime stamped at create time, the
ownership is read again from the daemon at the instant of the act, and the
egress sidecar is refused whatever a fault asks for.

## `load`

The whole block is in [Load](/docs/concepts/load). One key is here because it
is the counterpart of `database.volume` above.

### `traffic`

```yaml
load:
  traffic:
    profile: .antifailure/traffic.json
    max_age: 336h
```

The committed record of what production actually serves. Without it
`safe_routes` is a list written from memory and nothing says how much of
production it misses. Measured on this repository on 2026-09-06: a migration
held an exclusive lock on nine relations for thirty seconds and the run over
four hand written routes reported 0.0 percent failed, because none of the four
reads the locked table.

`af traffic record` writes the profile from an OpenTelemetry trace export or a
combined format access log, both files a collector or a reverse proxy already
wrote. It carries the endpoint mix, the arrival rate, production's p95 per
route and the peak concurrency, and no request body, header, query string or
identifier. Nothing in it opens a socket and no application code changes, which
is why the result is safe to commit, which it has to be: the check running on a
pull request cannot reach production.

With a profile, the traffic dimension states what fraction of production's
requests the run actually sends and names the heaviest route it never touches,
the arrival rate is stated beside production's own, and `p95_increase` becomes
able to fire under a source that carries no durations of its own.

A profile past `max_age` is refused rather than quoted. Fourteen days by
default, where the volume profile's is thirty: an endpoint mix moves at the rate
a team ships, and a volume profile at the rate a business grows.

## `fidelity`

| Key | Notes |
| --- | --- |
| `enabled` | On by default. Turning it off means the inventory is not taken, which is not the same as everything having passed. |
| `require` | Dimensions every component of which must be reproduced: `services`, `database`, `third_party`, `auth`, `runtime`, `traffic`, `datastores`, `topology`. See [inventory](/docs/concepts/inventory). |

There is no threshold here. A single percentage hides the one dimension that
matters to a particular change, so what a manifest requires is a dimension by
name.

## `runtime`

| Key | Notes |
| --- | --- |
| `provider` | Which runtime places the environment. `local` and `kubernetes` are built in, and a build registers any others it carries. The schema keeps no list, the way `datastore.engine` keeps none: a name this build has no runtime for is refused by name, against the runtimes that build actually has, rather than substituted. |
| `ttl` | How long an environment lives. |
| `max_ttl` | The furthest `af env extend` may push an environment's expiry, measured from creation. |
| `idle_sleep` | Suspend after this long with no traffic. |
| `domain` | Wildcard domain for preview URLs. |
| `namespace_prefix` | Prefix for Kubernetes namespaces. |
| `kubeconfig_context` | Which cluster. Naming it stops an environment landing on whatever context happened to be current. |
| `requires` | What a target must offer for this repository, as tag equals value. See below. |
| `targets` | The places an environment may be placed, in preference order. See below. |

### Placement

Most repositories have one place environments run, name it in `provider`, and
never write either of the last two keys. `targets` is for the case where there
is more than one: two clusters in two regions, a pool with more memory, an
isolated pool for repositories that handle regulated data.

```yaml
runtime:
  provider: kubernetes
  domain: preview.example.com
  requires:
    region: eu-west-1
  targets:
    - name: frankfurt
      kubeconfig_context: eu-prod
      domain: eu.preview.example.com
      tags:
        region: eu-west-1
        class: standard
    - name: virginia
      kubeconfig_context: us-prod
      domain: us.preview.example.com
      tags:
        region: us-east-1
        class: standard
```

A target inherits `provider`, `domain`, `namespace_prefix` and
`kubeconfig_context` from the block above it, so a fleet of clusters is one
provider line and a list of contexts rather than the same four settings written
out per target. `af explain` prints each target with its tags and marks the one
this manifest would be placed on.

**The tags are declared here rather than discovered from the cluster**, and that
is deliberate. A kubeconfig context is a name on somebody's laptop and it does
not say which region the cluster is in. Putting the claim in the repository puts
it under review, next to the requirement that reads it.

**Placement is a pure function of this file.** The first target satisfying every
requirement wins, every time, on every machine. `af up`, `af status`, `af logs`
and `af down` each decide independently and have to agree: a placement that
consulted a cluster's health would send `af up` to one cluster and `af status` to
another the moment one of them was unreachable, and the second command would
report that your environment does not exist.

**A requirement nothing can satisfy is refused rather than ignored**, when the
manifest is read, before anything is dispatched:

- `requires` with no `targets`. There is one runtime, it carries no tags, and so
  nothing could ever match.
- A requirement no declared target offers. The message names what the targets do
  offer, because the fix is usually a typo in the value.
- Two targets with one name, or two Kubernetes targets resolving to one cluster.
  Choosing between two targets on one cluster decides nothing.

**The `region` tag is read by more than placement.** It is what fills the region
an organization policy's `allowed_regions` rule compares against, so a target
that carries one can be refused by a residency policy and a target that carries
none cannot be. See [policy](/docs/enterprise/policy).

**More than one target requires an enterprise license** carrying `multi_runtime`;
see [multiple runtimes](/docs/enterprise/runtimes). One target needs no license.
It decides nothing, it only says where the runtime you already had is, which is
what a residency policy reads.

## `infrastructure`

| Key | Type | Notes |
| --- | --- | --- |
| `stacks` | list | The stacks that declare production, at least one, at most fifty. |

Each entry:

| Key | Type | Notes |
| --- | --- | --- |
| `source` | string | `terraform`, which is the only value today. It covers OpenTofu, which writes the same language. |
| `path` | string | The stack's directory, relative to the repository root. It must exist, be a directory, and hold at least one file the source can read. |
| `workspace` | string | Which workspace holds production, for this stack. |
| `var_files` | list | The variable files that describe production, in the order they would be passed. |

```yaml
infrastructure:
  stacks:
    - source: terraform
      path: infra/terraform/stacks/control-plane
      workspace: production
      var_files:
        - infra/terraform/stacks/control-plane/production.tfvars
```

Every other section of the manifest describes the **copy**: what to build, what
to run, what it may reach. This one describes **production**, and it is the only
one that does. Nothing in it changes what an environment builds or starts. It
says where the declaration of production lives, so that a copy can be compared
against what production is declared to be rather than against what somebody
remembers it being.

**Every key belongs to one stack.** A workspace is selected inside a single root
module and a variable file is passed to a single invocation, so both sit beside
the directory they are arguments to rather than over the list. `source` is per
stack for a second reason: a repository that declares its cloud in one tool and
its workloads in another is the ordinary case, not the exotic one, and one
source over the whole list could not describe it.

**`path` names a stack, not every directory with configuration in it.** A stack
is the unit that is deployed on its own. A repository that splits its
infrastructure by concern names one entry for each; a repository with one stack
and four modules under it names one. The modules a stack calls are building
blocks, and naming them here points the comparison at a library rather than at
the thing built from it.

**A directory that exists and holds nothing the source can read is refused.**
Mistyping the last segment of a deep path usually lands on a directory that is
really there, because the parent and its siblings are real, so an existence
check alone says yes. "There is a directory here" and "there is a stack here"
are different facts.

It looks only in the directory itself: a `.tf` file three levels down belongs to
a module the stack calls, and accepting a parent because something nested under
it has Terraform in it would accept the repository root of every repository that
has any.

For `terraform` it counts `.tf` and any `.json`. The second is deliberate and
generous. The reader's best input is the output of `terraform show -json`, which
is the fully resolved form, so a stack directory may legitimately hold a plan
and no configuration at all, and a `.tf` only rule would refuse exactly the
input that produces the best answer. Telling a plan from a state file somebody
renamed needs the file's own contents, which is the reader's job rather than
this check's, so a directory holding an unrelated JSON file is accepted here and
the reader reports honestly that it found nothing in it. That is the direction
to be wrong in: accepting a directory the reader finds nothing in costs one
empty answer, and refusing one it would have read blocks correct work.

**The list of sources carries exactly the tools a reader exists for.** A value
the manifest accepted and nothing could read would look like a configured
feature and behave like a missing one, so a new source arrives in the same
change as the reader that gives it meaning rather than ahead of it.

**`af init` drafts `source` and `path` and never `workspace` or `var_files`.**
It reads the stacks out of the tree, which is a fact the repository states.
Which workspace holds production, and which of `production.tfvars`,
`staging.tfvars` and `dev.tfvars` describes it, is stated nowhere, and this is
the one section nothing downstream can check: a wrong variable file would
compare your copy against staging and report a number that looks right. So both
are left for you, and `af init` says that it left them.

**A path that is not in the repository is refused here.** Unlike a service path
or a Dockerfile, nothing downstream would report it: a directory that is not
there declares no resources, and no resources is the same answer an application
with no infrastructure gives. The refusal names the entry and the line.

## `github`

| Key | Read by | Notes |
| --- | --- | --- |
| `mode` | `af explain` only | `actions`, `app` or `off`. Which half does the work is decided by your workflow, which has the address of a control plane or does not. |
| `comment` | `af change`, `af ci` | Whether to maintain one comment on the pull request. |
| `fork_policy` | `af ci`, `af up`, `af test`, `af load run` | `never`, `label` or `always`. Read from the BASE branch, not from the pull request. |
| `teardown_on` | `af explain` only | Accepted and read by nothing. Teardown is unconditional. |

**`fork_policy`** is enforced in the engine, before an environment is named and
before the Docker daemon is touched, on `pull_request` and on
`pull_request_target`. The policy is read from the base branch rather than from
the checked out tree, because the manifest is a file in your repository and a
fork's pull request carries its own copy of it: reading the setting from there
would let anybody lift their own restriction. With `label`, `af ci` exits `9`
until the label is there. With `never` it exits `0` having tested nothing, so a
fork's pull request is not protected by the check. A checkout that does not carry
the base branch falls back to `label` and says so. The policy also applies on
GitLab CI, Bitbucket Pipelines, Azure Pipelines and Jenkins, where the label cannot
approve a pull request. See [Forks](/docs/guides/github#forks).

The control plane applies `label` behaviour to every repository regardless of
what this says, and cannot do otherwise, for the reason two paragraphs down. Its
approval covers that exact commit: the next push withdraws it.

**`comment: false`** makes `af change` and `af ci` write `comment=false` to
`GITHUB_OUTPUT`, and the workflow's comment step is gated on it. The report
files are still written. That is the distinction the setting draws: do not
comment, not do not produce a report. The same `report.md` is the job summary
and the payload a control plane is sent, and a publish step that reads a file
somebody deleted fails rather than skipping. Outside GitHub Actions there is no
pull request for the setting to be about and nothing changes. Which half writes
the comment is still not this setting's business: with a control plane it
maintains one and the workflow's own step stands down, and without one the
workflow comments for itself.

**`mode` and `teardown_on` are read by `af explain` only**, and that is worth
being blunt about rather than leaving somebody to find out by setting one.
Removing `close` from `teardown_on` does not stop a closed pull request being
torn down, and no combination of its values turns teardown off. Teardown is
always asked for when the pull request closes or merges, when a newer commit
supersedes the run, and when the check times out, because a run that is stopping
leaks its environment if nothing cleans up after it. `af ci` tears down before
it writes the report, whatever the outcome, including on a cancelled job. The
`ttl` outcome is real and comes from a different key,
[`runtime.max_ttl`](#runtime).

The reason those two are inert is architectural rather than an oversight, and it
is the sentence the whole product rests on: **the hosted control plane never
reads your manifest.** The manifest lives in your repository beside your code,
and the control plane holds organizations, policy and aggregated reports. A
control plane that read the manifest would be a control plane that had to fetch
your repository, which is the boundary this product exists to keep. Anything in
this block that only a control plane could act on is therefore not acted on.

A test in `internal/manifest` fails if one of these fields gains a reader
without this table being updated, and if a new field is added to the block
without being classified, so this list cannot go quietly out of date.

## When the manifest is wrong

```
AF-MAN-001 No antifailure.yaml was found in /path or any parent folder.
AF-MAN-002 The manifest at ./antifailure.yaml is not valid: services[0].port
must be between 1 and 65535
AF-MAN-003 The antifailure.yaml at ./antifailure.yaml uses schema version 2,
which this version of Antifailure does not understand.
AF-MAN-005 The manifest is larger than the 1.0 MiB limit.
AF-MAN-006 The path ../secrets in the manifest resolves outside the repository.
```

The schema refuses a key it does not know, so a typo is an error at the line
rather than a setting that silently does nothing.

`af doctor` validates without running anything, which is the fast way to check
an edit.

## The JSON Schema

`schemas/manifest.v1.json` is the source of truth, and the Go types mirror it. A
test validates real manifests against both, so a field in one and not the other
fails the build. Point your editor at it for completion and inline errors.

Related: [detection](/docs/concepts/detection), [egress](/docs/concepts/egress),
[providers](/docs/providers/overview).
