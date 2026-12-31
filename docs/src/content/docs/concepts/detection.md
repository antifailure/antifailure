---
title: Detection
description: How af init reads a repository, and what it does when it is not sure.
sidebar:
  order: 9
---

`af init` reads what is already in the repository and writes a manifest from it.
It reads the names of environment variables in Compose. It does not copy their values into the manifest.
For secrets that only the application checks, it can generate a random value in
`.antifailure/generated.env`. Keep that file private.
If one local authentication module reads the application's own username,
password and signing key, the draft can generate those missing values too.
The Variables table names them.

```sh
af init
```

It does not ask you to describe your application. Your application already
describes itself, in the files you use to run it.

## What it reads

| Source | What it yields |
| --- | --- |
| `package.json`, `go.mod`, `requirements.txt`, `Gemfile` | Language, version, start command, scripts |
| `Dockerfile`, `docker-compose.yml`, `Procfile` | Services, ports, commands, dependencies |
| Dependency lists | Third party APIs, which become egress rules |
| Migration directories, and a `migrate` script in `package.json` that only runs one program | The migrate command |
| `vercel.json` and `vercel.ts` crons and schedules | Scheduled routes, fired with [`af cron run`](/docs/guides/webhooks#scheduled-routes) |
| `*.tf` files | The Terraform root modules, which become [`infrastructure.stacks`](/docs/reference/manifest#infrastructure) |
| Test scripts, `go.mod` with tests, pytest configuration, `Cargo.toml` | [Checks](/docs/guides/cli-or-library). Beside a web service, Node and Python tests run in a container, and the rest are listed and not drafted |

A Node workspace member with a start script can be a service without a
framework. The workspace can be inside another folder. A library without
a start script or a server dependency stays out of the service list.

For a web service, detection follows package scripts in GitHub Actions.
If a check needs earlier scripts, the summary names those steps and
leaves the check out. Run the full job to include its setup. Missing CI
information alone does not exclude a check.

If detection finds only checks, the file holds those checks and init says that
it found no app to start.

The dependency list is the one that surprises people. A `stripe` dependency
can produce a sandbox rule for `api.stripe.com`. Without a test key, the draft
blocks calls and reports the integration as untested. A `resend`
dependency produces one for `api.resend.com` in capture mode, and a `sentry`
dependency produces a block with a sentence saying why.

Terraform is the one source where finding the files is not the whole job.
Every directory holding a `.tf` file is a module and most of them are not root
modules, so detection reads the `module` blocks, takes out the directories
something calls with a local source, and drafts what is left: the units that
are planned and applied on their own. A repository that only publishes modules
gets no section and a sentence saying why, because "we found no infrastructure"
and "we found only building blocks" are different facts.

It never drafts a stack's `workspace` or `var_files`, and it says so under its
own heading. Which workspace holds production, and which
of `production.tfvars`, `staging.tfvars` and `dev.tfvars` describes it, is not
stated anywhere in a repository. A file name is not a fact, and this is the one
section of the manifest that describes production rather than the copy, so
nothing downstream could catch a wrong answer.

## Cloud deployments

`af init` reads AWS ECS task JSON, Google Cloud Run and Azure Container
Apps YAML, and literal Terraform resources for those platforms.
It keeps the local draft and questions. It can add one process for an
unused Dockerfile when the image name matches the folder and the final
stage has its own `CMD` or `ENTRYPOINT`.

The copy uses the image command. In all three examples, move startup
from the cloud file into the Dockerfile. The port comes from `EXPOSE`
or the container's declared port. Azure ingress counts only for a single
container. A Cloud Run service without a port gets 8080, and any other
process without one is a worker. When the files allow
more than one port or build folder, the app is not added. A project
with checks and no web service stays as it is.

An app that has its own command in the cloud file is added only when the
project has no other service and the app has a port.

The summary lists setting names without values and points out command
overrides. No cloud command is copied.

## What it says it is unsure about

```
Assumed
  database.present                         yes
  service.web.port                         3000

  These were not detected with confidence. Check them before you commit.
```

A guess presented as a fact is worse than a question. Anything inferred rather
than read is listed under **Assumed**, so the things worth a second look are
the short list rather than the whole file.

`af init` asks only when there is a real choice, such as two files that name
different ports. When there is one possible answer it takes it and lists it here.
Answer a question with its number or its name. To change a value afterwards, edit
the file, or run `af init` with `--answer service.web.port=4000`.

## What it leaves out

```
Not added, nothing in the code waits for requests: tools/seed, tools/report.
Not added, in a folder for examples, docs or tests: examples/shop, docs.
```

A Go program becomes a service when its own code, or a package of the repository
it imports, starts a server. Command line tools do not, so they are named here
and left out. A service directory excluded by the root `.dockerignore` is listed
under **Not added** unless the service has its own build context or uses a
published image. Programs in folders named `examples`, `docs` or `tests` are
left out when the repository has an application outside them.

## When it cannot decide

`af init` asks at most three questions. With no terminal or after the third
question it uses the remaining defaults. If a required answer has no default,
it stops and names the question. Check whether a service also runs migrations
on startup before running a separate migration command.

## Re-running it

`af init` writes the manifest once and does not regenerate it. Nothing rewrites
it behind your back, so an edit you make survives, and a later `af init` on a
repository that already has one tells you it is there rather than replacing it.

If the repository has changed enough to want a fresh look, delete the manifest
and run it again, or read the new one against the old with `git diff`.

Related: [the manifest reference](/docs/reference/manifest), [building](/docs/guides/build).
