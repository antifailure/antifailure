---
title: Error reference
description: Every error Antifailure can return, what causes it, and what to do about it.
sidebar:
  order: 3
---

Every user facing error carries a code of the form `AF-<AREA>-<NNN>`.
This page is generated from `engine/internal/errors/catalog.yaml`, so it
cannot fall behind the code: a code with no entry here fails the build, and
an entry that nothing returns fails it too.

## Exit codes

Scripts can branch on these. They are stable.

| Code | Meaning |
| --- | --- |
| `0` | Success. |
| `1` | A generic failure. The message says what. |
| `2` | The command was used incorrectly. |
| `3` | Configuration is wrong or incomplete. |
| `4` | Authentication or authorization failed. |
| `5` | A provider failed. Often retryable. |
| `6` | A policy denied the operation. |
| `7` | Verification failed. Masking or an invariant. |
| `8` | A test failed. Agent verdicts or load thresholds. |
| `9` | Nothing was measured. No workflow reached a verdict, or a workload did not finish. |
| `10` | Interrupted, or a teardown left resources recorded. Run `af down` again. |

26 further codes are reserved for features this version does not have. They are in `engine/internal/errors/catalog.yaml` and are left out here because this page is for looking up an error you have actually seen.

## Agents

### AF-AGT-001

Antifailure's runner could not be started: {detail}

**What to do.** Run 'af doctor' to check that the runner and its browsers are installed.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/agents](/docs/concepts/agents) |

### AF-AGT-002

Task {workflow} failed: your app did not do what the task expected.

**What to do.** Read the task's steps and trace to see what the page showed. Then fix the app, or correct what the task expects.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/workflows](/docs/guides/workflows) |

### AF-AGT-003

Antifailure's runner returned no output that could be read: {detail}

**What to do.** Read the output above to see what went wrong in the runner. Your app did not cause this.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/agents](/docs/concepts/agents) |

### AF-AGT-004

Antifailure's runner could not be found: {detail}

**What to do.** Install it with 'af runner install'. If you built Antifailure from source, use 'af runner install --from <your antifailure checkout>/runner', or point at a checkout with --runner.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/agents](/docs/concepts/agents) |

### AF-AGT-005

The {provider} key was not accepted: {detail}

**What to do.** {next_step}

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/model-keys](/docs/guides/model-keys) |

### AF-AGT-006

The {provider} endpoint could not be reached: {detail}

**What to do.** {next_step}

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/model-keys](/docs/guides/model-keys) |

### AF-AGT-007

Something that should have been checked was not: {detail}

**What to do.** The rows above say what stopped each task, data rule (invariants in antifailure.yaml) or check. Fix those, then run again. To accept this, set 'policy.workflows_unverified: warn' if the project has no tasks yet, or 'policy.unevaluated: warn' for data rules and checks.

| | |
| --- | --- |
| Exit code | `9` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verdicts](/docs/concepts/verdicts) |

### AF-AGT-010

Data rule {invariant} did not finish within {timeout}.

**What to do.** Make the data rule cheaper; it is under invariants in antifailure.yaml, runs after every task and must be a quick read.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/invariants](/docs/guides/invariants) |

### AF-AGT-011

Data rule {invariant} is not read only.

**What to do.** Look under invariants in antifailure.yaml for the rule. Rewrite it as a single SELECT; data rules run inside a read only transaction.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/invariants](/docs/guides/invariants) |

### AF-AGT-012

Data rule {invariant} does not hold: {detail}

**What to do.** Look under invariants in antifailure.yaml for the rule. Run the statement against the app copy's database to see every row that breaks the data rule.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/invariants](/docs/guides/invariants) |

### AF-AGT-020

There is nothing to explore: {detail}

**What to do.** Add a goal under explore in antifailure.yaml, and set explore.enabled to true.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/exploration](/docs/concepts/exploration) |

### AF-AGT-021

There is no goal called {goal} under explore.

**What to do.** Run 'af explain' to see the goals in antifailure.yaml, then check the spelling.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/exploration](/docs/concepts/exploration) |

### AF-AGT-022

There is no test user called {persona}. antifailure.yaml declares {personas}.

**What to do.** Pass one of those names to --persona. Or add the test user under personas and run 'af up' to create it.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/exploration](/docs/concepts/exploration) |

### AF-AGT-023

One of the options for this exploration is not valid: {detail}

**What to do.** A start path begins with /. A viewport is phone, tablet, desktop or WIDTHxHEIGHT. A budget is a step count or a duration such as 5m. 'af explore --help' lists the sizes.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/exploration](/docs/concepts/exploration) |

### AF-AGT-024

Task {workflow} reached its limit before it finished: {detail}

**What to do.** If the task really is that long, raise budget.steps or budget.duration for {workflow}. Otherwise read its trace to see where it waited or repeated itself. This counts as blocked. It is not a pass, and it does not mean your change failed.

| | |
| --- | --- |
| Exit code | `9` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/workflows](/docs/guides/workflows) |

### AF-AGT-025

The browser for Antifailure's runner cannot start: {detail}

**What to do.** {next_step}

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/agents](/docs/concepts/agents) |

### AF-AGT-026

Check {check} failed: {detail}

**What to do.** Run the same command yourself and read its output. Then fix the code or what the check expects. To accept the failure, set 'policy.check_failed: warn'.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/cli-or-library](/docs/guides/cli-or-library) |

## Build

### AF-BLD-001

The build for service {service} failed after {duration}.

**What to do.** Read the build log above. The first error line names the step that failed.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-002

The Dockerfile for {service} is not valid at line {line}: {detail}

**What to do.** Fix the line and run 'af up' again.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-003

The build context for {service} is {size}, above the {limit} limit.

**What to do.** Add large folders to .dockerignore; the build does not need them.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-004

The build context for {service} has more than {count} files. The limit was reached at {path}.

**What to do.** Add generated folders to .dockerignore.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-005

The build for service {service} failed after {duration}. It used {dockerfile} with the repository root as the build context.

**What to do.** If the Dockerfile expects to be built from its own folder, as with 'docker build {dir}', set build.context to {dir} for this service. Otherwise read the build log above. The first error line names the step that failed.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-BLD-006

Docker refused the build request for service {service}: {detail}

**What to do.** Fix what the message names, then run 'af up' again. If it names a Dockerfile, check that the path is correct inside build.context and that .dockerignore does not exclude it. Nothing was built, so no build log exists.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-007

The build request for service {service} ended early: {detail}

**What to do.** Run 'af up' again if the build was cancelled or Docker had a temporary problem. If Docker is unreachable, run 'af doctor'. Nothing was built, so no build log exists.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-010

No way to build {service} was found.

**What to do.** Add a Dockerfile to {path}, or set services.{service}.build to a strategy from the antifailure.yaml reference.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-011

.dockerignore excludes {dockerfile}, the Dockerfile for {service}, so Docker cannot build it.

**What to do.** Add '!{dockerfile}' to .dockerignore.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-012

The Dockerfile {dockerfile} for {service} is outside the build context {context}.

**What to do.** Set build.context to a folder that contains the Dockerfile, or move the Dockerfile inside the current one.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-013

The migrate command for service {service} runs {binary}, but {image} does not contain it.

**What to do.** Add a Dockerfile for {service} that installs {binary}, or set build.image to an image that has it. You can also remove migrate and take the tables from the safe database copy. In that case, run 'af golden refresh' to bring in newer migrations.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/build](/docs/guides/build) |

### AF-BLD-014

The build cache setting {variable} is not usable: {detail}.

**What to do.** Give each cache entry a type, such as type=local,src=DIR or type=registry,ref=IMAGE. Separate entries with one semicolon, and set AF_BUILDX_BUILDER to a docker-container builder. To build without a cache, unset the cache variables.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/github](/docs/guides/github) |

## Fault injection and crash recovery

### AF-CHS-001

A fault targets {target}, which this app copy does not have: {detail}

**What to do.** Use a target the app copy is running. 'af status' lists them, and 'af chaos list' lists the ones a fault can reach.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-002

The {kind} fault is not set up correctly: {detail}

**What to do.** Correct the fault in the chaos block of antifailure.yaml. The reference page lists the settings each kind needs.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-003

The fault {fault} could not be injected into {target}: {detail}

**What to do.** Read the container's error above and fix it. Recovery was not tested.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-004

The fault {fault} had no effect on {target}: {detail}

**What to do.** Fix the fault, or the app copy it targets, then run again. Recovery was not tested.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-005

The fault {fault} was refused, because it would affect more than {target}: {detail}

**What to do.** Limit the fault to this app copy. For disk_fill, set database.data_filesystem.size_bytes to a size that holds the database with room left to fill. The fault then fills that space and leaves your machine's disk alone. If the message says the fault is over a limit, make the fault smaller.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-006

The database did not come back within {timeout} after the fault {fault}: {detail}

**What to do.** Read the database's log to see how far recovery got. The recovery checks have no result.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-007

Faults cannot be used on the {provider} runtime.

**What to do.** Run the chaos tests on the local runtime.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-008

The database lost data after {fault}, although it had confirmed the data was saved: {detail}

**What to do.** Open the finding to see how many commits are missing. The cause is in the database or its settings.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-CHS-009

Recovery after {fault} could not be fully checked: {detail}

**What to do.** Read what could not be measured, fix it, then run again. Do not treat this as a pass.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

## Control plane

### AF-CP-003

The control plane could not complete this request.

**What to do.** Try once more. If it fails again, report it with the requestId from the response.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CP-004

The control plane refused this request as a possible cross-site request.

**What to do.** Reload the page and try again. If it fails again, report it with the requestId from the response.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

## Control plane

### AF-CPL-001

No token for the Antifailure control plane is set.

**What to do.** Run 'af login' then 'af token create ci', and set AF_CONTROL_PLANE_TOKEN to what it prints. Everything except this command works without one.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CPL-002

The Antifailure control plane has no app copy called {env}.

**What to do.** Check the name with 'af env list'. If it is right, check that the machine that created it was sending events to this control plane.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CPL-004

This machine is not signed in to {origin}.

**What to do.** Run '{command}' to sign in. You only need this for commands that use your account.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CPL-005

Your sign in to {origin} on this machine expired.

**What to do.** Run '{command}' to sign in again.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CPL-006

{origin} no longer accepts the sign in saved on this machine.

**What to do.** Run '{command}' to sign in again. Your token was revoked, or you were removed from its organization.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

### AF-CPL-007

Your sign in to {origin} does not include the permission this command needs: {detail}

**What to do.** Run '{command}' and approve the permission in the browser.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [self-hosting/control-plane](/docs/self-hosting/control-plane) |

## Database

### AF-DB-002

The source database at {host} could not be reached.

**What to do.** Check that this machine can reach the host and that the connection string names the right port.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-003

The source database is Postgres {found}, but this provider supports {supported}.

**What to do.** Set database.version to the source's version if {supported} includes it. Otherwise set database.provider to one that supports Postgres {found}. The docker provider supports every major version that has a stock postgres image.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-004

The safe database copy {version} no longer exists.

**What to do.** Run 'af golden list' to see the database copies you have, or 'af golden refresh' to make one. 'af up' picks a version for you.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-005

The safe database copy {version} cannot be deleted, because {count} app copies still use it.

**What to do.** Run 'af down' on those app copies first, or keep this version.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-006

The provider's branch limit ({limit}) is reached.

**What to do.** Run 'af down' on unused app copies or raise the limit in the provider settings.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/limits](/docs/providers/limits) |

### AF-DB-007

The source database uses the extension {extension}, but the Postgres image for the safe database copy does not include it.

**What to do.** Set database.image to an image that includes {extension}, such as pgvector/pgvector:pg17 or postgis/postgis:17-3.5, and add {extension} to database.extensions. If the extension loads when the server starts, such as timescaledb, citus or pg_cron, also add it to database.preload_libraries. You can also use a hosted provider whose Postgres already has {extension}.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-008

The database provider {provider} at {endpoint} rejected your credential.

**What to do.** Check the value of the variable named by database.api_key_env. The provider received it and answered 401.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-009

The Database Lab Engine at {endpoint} has no snapshot to copy from: {detail}

**What to do.** Wait for the engine to finish getting its data, then refresh again. GET /instance/retrieval shows its progress.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [providers/dblab](/docs/providers/dblab) |

### AF-DB-011

The related rows chosen by your subset settings could not be copied: {detail}

**What to do.** Run 'af explain' to see the subset settings in use. Check that the seed table and the columns in its condition exist in this database.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/subsetting](/docs/concepts/subsetting) |

### AF-DB-012

No safe database copy here was made for this project. {count} were made for something else.

**What to do.** Run 'af golden refresh' to make one from the source in antifailure.yaml. A safe database copy only matches if the project, source database, masking rules, subset and Postgres version are all the same.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-013

The database seed command failed: {detail}

**What to do.** Run this command yourself against an empty database of the same version to see the error: {command}

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-014

The app copy {env} has no database yet.

**What to do.** Run 'af up' to create one.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-015

The published safe database copy {version} in {store} belongs to a different project.

**What to do.** Run 'af golden pull <version>' with a version this project published. Or run 'af golden refresh' on a machine that can reach the source database.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-016

database.source_url_env names {variable}, but no configured source has its value.

**What to do.** Set {variable} to a read only connection string for the database to copy. Export it in this shell, add it to .env, or run 'af secret set {variable}'. To work without a production database, remove database.source_url_env and set database.seed.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-017

The role in the connection string cannot read the whole source database: {detail}

**What to do.** Grant the access listed above, in every schema and not only public: 'GRANT USAGE ON SCHEMA <schema> TO <role>', 'GRANT SELECT ON ALL TABLES IN SCHEMA <schema> TO <role>', and the same for ALL SEQUENCES. For anything listed as row level security, run 'ALTER ROLE <role> BYPASSRLS', because a grant is not enough.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-018

Row level security stops pg_dump from reading the source database with this role: {detail}

**What to do.** Run 'ALTER ROLE <role> BYPASSRLS', or connect as the owner of the tables if row level security is not forced on them.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-019

{program} stopped while copying the source database: {detail}

**What to do.** Run 'af golden refresh -v', or run {program} yourself with the same connection string, to see the full output. Your source database was only read, so nothing in it changed.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-020

Test users cannot be created, because {provider} only creates users through its own API and no sandbox tenant is set.

**What to do.** Set auth.url or auth.domain to a sandbox, development or staging tenant, and set auth.sandbox: true. Never use your production tenant.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/personas](/docs/guides/personas) |

### AF-DB-021

{provider} rejected the admin token used to create test users.

**What to do.** Check the variable named by auth.token_env. It must hold a key for the sandbox tenant that is allowed to create users.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/personas](/docs/guides/personas) |

### AF-DB-022

No users table was found, so the test users that sign in could not be created.

**What to do.** Set auth.table to the name of your users table. If you create users another way, set auth.adapter: seed to run your own command for each test user. If a test user never signs in, give it 'login: none' under personas.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/personas](/docs/guides/personas) |

### AF-DB-023

The source database refused the connection: {detail}

**What to do.** Check the user, password and database name in the variable named by database.source_url_env. The host and port are right, because a server replied.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-024

The variable named by database.source_url_env does not hold a valid connection string: {detail}

**What to do.** Use the form 'postgres://user:password@host:5432/dbname'. In the password, percent encode any character outside A to Z, 0 to 9 and '-._~'.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-025

Test users cannot be created in {provider}, because the admin token is empty.

**What to do.** Set the variable named by auth.token_env to the sandbox tenant's admin token.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/personas](/docs/guides/personas) |

### AF-DB-030

Your migrations failed on the test database: {detail}

**What to do.** The report names the statement that failed. Fix the migration and push again. It could fail the same way in production.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/insights](/docs/concepts/insights) |

### AF-DB-031

The migration check {rule} fails this project's policy: {detail}

**What to do.** Review the finding in the report and fix the migration before you merge.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verdicts](/docs/concepts/verdicts) |

### AF-DB-032

The previous version of your app breaks after this migration: {detail}

**What to do.** Both versions run at once during a rolling deploy, so split the change. Add the new column and write to both, then move the readers over, then drop the old column in a later deploy.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/insights](/docs/concepts/insights) |

### AF-DB-033

Your migrations were not tested in this run: {detail}

**What to do.** The report above names what was missing. Fix that and run again, or pass --no-rehearsal to skip the migration test on purpose.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/insights](/docs/concepts/insights) |

### AF-DB-034

The Postgres server named by {variable}, at {host}, could not be reached: {detail}

**What to do.** Check that {variable} holds a connection string for a server this machine can reach. The pgurl provider keeps safe database copies and app copy databases on this server. It is separate from your source database.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [providers/pgurl](/docs/providers/pgurl) |

### AF-DB-035

The role {role} on {host} is not allowed to create databases.

**What to do.** Run 'ALTER ROLE {role} CREATEDB' as a role that may grant it. The pgurl provider needs this for the role in {variable}, because it creates a database for each safe database copy and each app copy. If your managed Postgres does not allow it, point {variable} at a Postgres you administer. You can still use the managed one as database.source_url_env, which only needs read access.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/pgurl](/docs/providers/pgurl) |

### AF-DB-036

Antifailure did not create the database {database} on {host}, so it will not write to it or drop it.

**What to do.** Rename the database, or remove it yourself if you do not need it. You can also point the provider at a server that has no database with that name.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/pgurl](/docs/providers/pgurl) |

### AF-DB-037

The role {role} on {host} is not allowed to create databases, and {vendor} does not let you grant it.

**What to do.** Point {variable} at a Postgres you administer, where safe database copies and app copy databases can be created. The fix in AF-DB-035 does not work on {vendor}: {reason}. You can still use {vendor} as database.source_url_env, which only needs read access. Source: {citation}.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/managed-postgres](/docs/providers/managed-postgres) |

### AF-DB-038

The image {image} cannot hold a safe database copy, because it declares {volume} as a volume and the data folder {datadir} is inside it.

**What to do.** Use an image that does not declare a volume over that path, or rebuild yours without it. Data in a declared volume is not saved with the image, so the safe database copy would be empty.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-039

The image {image} runs Postgres {found}, but database.version is {declared}.

**What to do.** Set database.version to {found}, or use an image built on {declared}.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-040

The extension {extension} from database.extensions could not be created in the image {image}.

**What to do.** Set database.image to an image that includes {extension}, or remove {extension} from database.extensions. Common images are pgvector/pgvector, postgis/postgis and timescale/timescaledb.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-041

The database copy is empty: the check found 0 tables. Its data should come from {origin}.

**What to do.** Check {origin}, then refresh again. The seed command may exit 0 without writing anything, or the source database may be empty. This copy was not published, so no app copy can use it. If you want a database with no data, remove both database.source_url_env and database.seed. You then get the tables your migrations create and no rows.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/goldens](/docs/concepts/goldens) |

### AF-DB-042

database.data_filesystem.size_bytes asks for {declared} bytes, but Docker has {memory} bytes of memory.

**What to do.** Lower database.data_filesystem.size_bytes to under half of Docker's memory, or give Docker more memory. This filesystem is held in memory, so one that is too large can crash Docker and every app copy on it.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-DB-043

The database does not fit in the size set by database.data_filesystem.size_bytes: it has {used} bytes of data and the limit is {declared} bytes.

**What to do.** Raise database.data_filesystem.size_bytes above the size of the data folder, and leave room for the fault to fill.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/chaos](/docs/guides/chaos) |

### AF-DB-044

The database build {image} could not open the data in the safe database copy {version}. The server said: {said}

**What to do.** Read the server's message above first, because it names the cause. If it reports a format problem, compare the pg_controldata output of the two builds, or set database.image to the build you are comparing against and make the safe database copy again. If it reports a permission or access error, use a build whose entrypoint can chown the data folder, as the published images do. Nothing was measured.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-045

The app copy {env} already runs its database on {running}, but this run asked for {asked}.

**What to do.** Run 'af down' and then run the comparison again. This deletes anything written to the app copy's database. To keep it, remove the image flag and measure the build it already uses.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-DB-046

The MySQL server at {host} did not complete a verified TLS connection, which is required for a source on another machine: {detail}

**What to do.** Give the server a certificate this machine trusts for {host}. If you accept the risk, add ?tls=preferred, ?tls=skip-verify or ?tls=false to the address. With any of these, someone between this machine and {host} can read the password and your unmasked rows.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/datastores](/docs/providers/datastores) |

### AF-DB-047

Supabase did not create the preview branch {name}. It returned the default branch of project {project}, which is your production database.

**What to do.** Run the command again. Supabase can do this on a project's first branch request. Antifailure did not connect to, write to or delete anything. If the default branch is now called {name}, rename it back in the Supabase dashboard under Branches.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/supabase](/docs/providers/supabase) |

### AF-DB-048

The Supabase branch {branch} is the default branch of project {project}, which is your production database. The request to {action} it was refused and nothing was sent.

**What to do.** Check which branch this app copy or safe database copy uses, with 'af env list' and the Branches page of the Supabase dashboard. If your default branch has a name that starts with af-, rename it back there. Antifailure never changes it.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/supabase](/docs/providers/supabase) |

### AF-DB-049

A request to {action} a Supabase branch had no branch id, so it was not sent.

**What to do.** This is a bug in Antifailure, and your configuration is fine. Run 'af env list' to see whether the app copy has a database branch, then report the command you ran.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/supabase](/docs/providers/supabase) |

### AF-DB-050

The app copy was removed, because its Supabase branch could not be disconnected from your project's mail provider ({reason}). Antifailure sent no mail.

**What to do.** Run 'af up' again. If it fails the same way, check that your Supabase access token may edit auth settings of branch projects. Run 'af env list' to confirm nothing was left behind.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [providers/supabase](/docs/providers/supabase) |

### AF-DB-051

This app copy's database is in use by another checkout ({checkout}). Its lease expires at {expiry}.

**What to do.** Run 'af down' in the other checkout, or wait until the lease expires. If the other checkout is on another machine, you must wait.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/supabase](/docs/providers/supabase) |

### AF-DB-052

Antifailure could not reach {target} ({detail}).

**What to do.** Run the command again. If it fails again, check that the database is running and that this machine can reach it.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [providers/databases](/docs/providers/databases) |

### AF-DB-053

The sessions of real people could not be removed from the copy of the database, so the copy is not used: {reason}

**What to do.** Fix the cause and run again. If a table refers to a session table, add it to auth.sessions in antifailure.yaml to empty it as well. If a permission is missing, let the database user truncate the table.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/personas](/docs/guides/personas) |

### AF-DB-054

People would have to wait while this migration runs: {detail}

**What to do.** The report names the statement and, when there is one, the safe way to write it. A long wait is fine if you stop the app for the deploy: policy.migration_lock.fail_ms in antifailure.yaml sets how long is too long.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/insights](/docs/concepts/insights) |

### AF-DB-055

Nobody can say what people would notice while this migration runs: {detail}

**What to do.** Fix what the report names and run af insights live again. If it could not judge a page, name another one with --route.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/insights](/docs/concepts/insights) |

### AF-DB-056

The version of your app that runs today gives errors when this migration runs: {detail}

**What to do.** Start that version on a copy that has the new migration, open the page and look for the first error in its log. Then change the migration so that both versions work with it, because both run at once during a deploy.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/insights](/docs/concepts/insights) |

## Detection

### AF-DET-001

No application could be found in {path}.

**What to do.** Add your services to antifailure.yaml by hand. The antifailure.yaml reference lists the minimum fields.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/detection](/docs/concepts/detection) |

### AF-DET-004

af init could not work out {question}, and there is no default.

**What to do.** Answer it with '--answer {id}=<value>', or run 'af init' in a terminal so it can ask you.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/detection](/docs/concepts/detection) |

### AF-DET-005

The antifailure.yaml that af init made is not valid, so nothing was written to {path}: {detail}

**What to do.** The message names the field and the reason. Fix that value in the project file it came from, then run af init again. If your project is correct, report this as a bug in Antifailure and include the message.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/detection](/docs/concepts/detection) |

### AF-DET-006

--answer {id}=... does not match any question about this repository.

**What to do.** Use one of: {known}

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/detection](/docs/concepts/detection) |

### AF-DET-007

{path} is a link, or not a normal file or folder, so nothing was written through it.

**What to do.** Replace {path} with a normal file or folder inside the checkout, then run the command again.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/detection](/docs/concepts/detection) |

### AF-DET-010

The changed files between {base} and {head} could not be read: {detail}

**What to do.** Pass the branch this change goes into with 'af change --base <branch>'. In a GitHub Actions job, fetch that branch first by setting 'fetch-depth: 0' on the checkout step.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/change-analysis](/docs/concepts/change-analysis) |

### AF-DET-011

The diff at {path} could not be read: {detail}

**What to do.** Create the file with 'git diff --unified=0 base...head'. Only this unified diff format is supported.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/change-analysis](/docs/concepts/change-analysis) |

### AF-DET-012

The changed files could not be read: {dir} is not inside a Git repository.

**What to do.** Run 'af change' from inside the repository checkout, or pass a diff you already have with 'af change --diff <file>'.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/change-analysis](/docs/concepts/change-analysis) |

## Dynamic security checks

### AF-DSC-001

The security check {rule} found a vulnerability in your app and proved it in the app copy: {detail}

**What to do.** Open the finding to see where it is and how to fix it, then run the test again. The exposed value is never shown.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/security](/docs/concepts/security) |

### AF-DSC-002

The security check {rule} does not allow this change: {detail}

**What to do.** Open the finding to see what to change. If the change is intended, set its key in the policy block of antifailure.yaml. The exposed value is never shown.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/security](/docs/concepts/security) |

## Enterprise

### AF-EE-004

All {seats} seats on your license are in use.

**What to do.** Remove an inactive member, or ask for more seats at https://antifailure.dev/contact. No existing member was removed.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [enterprise/licensing](/docs/enterprise/licensing) |

### AF-EE-010

Your organization's policy {policy} does not allow this app copy: {detail}

**What to do.** Change the repository to follow the policy, or ask an organization administrator to review {policy}.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [enterprise/policy](/docs/enterprise/policy) |

### AF-EE-011

antifailure.yaml lists {count} places to run app copies, and your license does not include {feature}.

**What to do.** Reduce runtime.targets to one, or install a license that includes {feature}. Nothing was created, and antifailure.yaml was not changed.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [enterprise/runtimes](/docs/enterprise/runtimes) |

### AF-EE-012

The provider {provider} needs a license with the {feature} feature: {reason}

**What to do.** Install a license that includes {feature}, or use a built in provider. Nothing was created. You can still remove what already exists.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [enterprise/licensing](/docs/enterprise/licensing) |

## Extensions

### AF-EXT-001

This build of Antifailure has an extension it cannot use: {detail}

**What to do.** Fix the extension's registration in the code that built this binary. Nothing was created.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [contributing/provider-authoring](/docs/contributing/provider-authoring) |

### AF-EXT-002

The {socket} extension {name} returned nothing and reported no error.

**What to do.** Fix the extension so it returns a usable value or an error. Nothing was created.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [contributing/provider-authoring](/docs/contributing/provider-authoring) |

## Fidelity

### AF-FID-001

The app copy does not match production on {dimension}, which antifailure.yaml requires: {detail}

**What to do.** Fix what the message names, or remove {dimension} from fidelity.require.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/inventory](/docs/concepts/inventory) |

### AF-FID-002

antifailure.yaml requires {dimension} to match production, but it could not be measured: {detail}

**What to do.** Run 'af fidelity' to see what could not be measured. Fix that, then run again.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/inventory](/docs/concepts/inventory) |

## GitHub

### AF-GH-003

Nothing ran, because of the fork policy on the base branch. {detail}

**What to do.** On GitHub, add the antifailure:allow label to the pull request. On another host, push its commits to a branch of your own repository. You can also change github.fork_policy on the base branch.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [getting-started/pull-requests](/docs/getting-started/pull-requests) |

### AF-GH-004

The github block could not be added to {path}, so the file was not changed: {detail}

**What to do.** Add 'github: {mode: actions, comment: true, fork_policy: label}' to antifailure.yaml by hand, then run 'af explain' to check it.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [getting-started/pull-requests](/docs/getting-started/pull-requests) |

## Infrastructure

### AF-INF-002

The provider is limiting how often it can be called, and asked to wait {retry_after}.

**What to do.** Antifailure retries by itself. If this keeps happening, lower the concurrency in antifailure.yaml.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [providers/limits](/docs/providers/limits) |

## Load

### AF-LOD-010

The load test could not run: {detail}

**What to do.** Start the app copy with 'af up', then check the load section of antifailure.yaml.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-011

The load test went over {count} of the limits in antifailure.yaml.

**What to do.** They are listed above, worst first. Fix the slowdown, or raise the limit.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-012

There is no load source called {source}.

**What to do.** Use otel for an OpenTelemetry trace export, access_log for a combined format log, or none. otel and access_log read the file at source_config.path.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-013

The scenario at {path} could not be read: {detail}

**What to do.** Fix the scenario file, then run 'af doctor' to check it again.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-014

{count} scenario checks failed.

**What to do.** Each one is listed above with its measured value. Fix the regression, or change what the scenario expects.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-015

The scenario {scenario} checked nothing: {detail}

**What to do.** If the scenario was blocked, add the routes it sends to load.safe_routes. If a check could not be measured, correct the step name it uses in the scenario file.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-016

The p95_increase limit could not be checked: {detail}

**What to do.** This limit needs production's own p95 for each route, which only a trace export has. Set source: otel, or use error_rate alone.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-017

The SQL workload could not be run: {detail}

**What to do.** Start the app copy with 'af up'. Then check the load.sql section of antifailure.yaml and the workload file it names.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-018

Some clients of the SQL workload could not connect, so it did not run: {detail}

**What to do.** Lower load.sql.clients, or raise max_connections on the database.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-019

The database's query statistics could not be read: {detail}

**What to do.** Start the database with -c shared_preload_libraries=pg_stat_statements. Or list the queries yourself and set load.sql.source to declared.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-020

No query to run was found in the database's statistics: {detail}

**What to do.** Send some traffic to the app copy first, so the database records queries. You can also allow writes with load.sql.writes, or list the queries yourself.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-021

The SQL workload measured nothing: {detail}

**What to do.** Read the reason above, and any errors listed with it. If no transaction was committed, fix what stopped them, then run again.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-022

The SQL workload went over {count} of the limits in antifailure.yaml.

**What to do.** Each one is listed above with its measured value. Fix the regression, or raise the limit.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/sql-workloads](/docs/concepts/sql-workloads) |

### AF-LOD-023

This build went over your limits when compared with the base branch: {detail}

**What to do.** The table of routes in the report shows the p95 of both versions. Fix the slowdown, or raise the limit under load.comparison.thresholds if the change is deliberate. The two versions ran one after the other on one machine, so small differences can be noise.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

### AF-LOD-024

The comparison with the base branch measured nothing: {detail}

**What to do.** Check that both versions received traffic on the same routes. A route that exists in only one version cannot be compared.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/load](/docs/concepts/load) |

## Manifest

### AF-MAN-001

No antifailure.yaml was found in {path} or any parent folder.

**What to do.** Run 'af setup' in the repository root. It creates one and does the rest of the first run.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-MAN-002

The antifailure.yaml at {path} is not valid: {detail}

**What to do.** Fix the reported line, then run 'af doctor' to check the file again.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-MAN-003

The antifailure.yaml at {path} uses schema version {found}, which this version of Antifailure does not understand.

**What to do.** Run 'af version' to see your version, then install one that supports version {found}.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-MAN-005

The antifailure.yaml at {path} is larger than the {limit} limit.

**What to do.** Remove generated or copied content from the file. It should only describe your services.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-MAN-007

An antifailure.yaml already exists at {path}, and af init does not change an existing file.

**What to do.** Edit the file yourself, or run 'af init --force' to replace it. --force discards every edit in the file, so read it first.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

## Masking and verification

### AF-MSK-001

The database copy {version} has no valid report that it passed the scan for personal data, so no app copy can use it.

**What to do.** Run 'af golden verify {version}' to scan it.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verification](/docs/concepts/verification) |

### AF-MSK-002

The scan of the database copy found data matching {detector} in {table}.{column}.

**What to do.** Add a masking rule for {table}.{column}, then run 'af golden refresh'. The value itself is never printed.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verification](/docs/concepts/verification) |

### AF-MSK-010

Masking could not run: {detail}

**What to do.** Fix each problem listed above. Give the column a rule that preserves it, or change the table so masking can address a row in it. Once 'af up' has created an app copy, 'af mask plan' shows what happens to every column.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/masking](/docs/concepts/masking) |

### AF-MSK-011

The scan could not read {table}.{column}, so the database copy cannot be used: {detail}

**What to do.** Give the scanner read access to {table}.{column}, then run 'af golden refresh'.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verification](/docs/concepts/verification) |

### AF-MSK-012

A masking file already exists at {path}, and 'af mask init' would overwrite its rules.

**What to do.** Edit the file yourself, or pass --force to replace your rules with new ones based on the schema.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/masking](/docs/concepts/masking) |

### AF-MSK-013

{table}.{column} ({type}) may hold a secret, judging by its name. The scan could not read it and no masking rule covers it.

**What to do.** Add a rule for {table}.{column} to masking.yaml, either nullify or hash_hex. Then run 'af golden refresh'.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verification](/docs/concepts/verification) |

### AF-MSK-014

The same identifier is masked to different values in two databases: {detail}

**What to do.** Give both columns the same masking rule or the same link. Until you do, joins between the two databases return the wrong people.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/masking](/docs/concepts/masking) |

### AF-MSK-015

Some databases were left out of the check that compares masking between them: {detail}

**What to do.** Set source_url_env on each datastore to the variable that holds its connection string. Export those variables, and check that this machine can reach every database.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/masking](/docs/concepts/masking) |

### AF-MSK-016

Masking was interrupted before it finished: {detail}

**What to do.** Start again from a fresh copy. For a safe database copy, run 'af golden refresh'. For an app copy, run 'af down' and then 'af up'. Do not mask the same data twice, because that changes values that are already masked.

| | |
| --- | --- |
| Exit code | `9` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/masking](/docs/concepts/masking) |

## Egress

### AF-NET-001

The request to {host} was blocked by the network rule {rule}.

**What to do.** If your app needs {host}, add a rule for it under egress in antifailure.yaml. Otherwise leave it blocked.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/egress](/docs/concepts/egress) |

### AF-NET-002

{request} is not a request that can be explained: {detail}

**What to do.** Pass a method and a URL, as in 'af net explain GET https://api.stripe.com/v1/charges'.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/cli#af-net-explain](/docs/reference/cli#af-net-explain) |

### AF-NET-010

No mock matched {method} {path} on {host}.

**What to do.** Fill in the example response that was written to {suggestion}, then run again.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/mocking](/docs/guides/mocking) |

### AF-NET-011

No message matching {match} arrived within {timeout}.

**What to do.** Check 'af net log' to see whether the request was refused, and 'af inbox list' for what did arrive.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/inbox](/docs/guides/inbox) |

### AF-NET-012

The webhook could not be delivered to {service}: {detail}

**What to do.** Run 'af status' to check that the service is up. Then check that webhook_path in antifailure.yaml is the right path.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/webhooks](/docs/guides/webhooks) |

### AF-NET-013

The app copy tried to reach {hosts}, which antifailure.yaml does not mention.

**What to do.** Add a rule for it under egress. To let the check pass without one, set policy.egress_surprise to 'warn'.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/verdicts](/docs/concepts/verdicts) |

## Differential oracle

### AF-ORC-001

antifailure.yaml has no oracle block, so there is nothing to compare with the last version.

**What to do.** Add an oracle block with at least one probe. The antifailure.yaml reference shows the format.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-002

The comparison with the last version has no requests to send.

**What to do.** Add at least one request under oracle.probes. Both versions receive the same requests in the same order.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-003

The version to compare against could not be found: {detail}

**What to do.** Set oracle.base_ref or load.comparison.base_ref to a branch, tag or commit that exists in this checkout. Fetch it first if it is only on the remote. The --baseline flag overrides both settings.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-004

Both versions are {commit}, so there is nothing to compare.

**What to do.** Commit your change, or set oracle.base_ref to the version you want to compare against.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-005

The version to compare against, {commit}, could not be checked out: {detail}

**What to do.** Check that this clone contains the commit. If it is a shallow clone, fetch more history.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-006

The {side} app copy has no web service to send requests to.

**What to do.** Add a service with kind web to antifailure.yaml. The comparison sends it HTTP requests.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-007

The app copy for the version to compare against did not start: {detail}

**What to do.** Check out that version and run 'af up' there to see the full build or migration error.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-008

The {side} database could not be read for the comparison: {detail}

**What to do.** Check that the database is reachable. To compare only responses, set oracle.database.enabled: false.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-009

The database copy {version} that this comparison needs is gone or no longer verified.

**What to do.** Run the comparison again. Both versions must use the same safe database copy.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/oracle](/docs/concepts/oracle) |

### AF-ORC-010

Your change behaves differently from the last version: {detail}

**What to do.** Read the differences above and fix any you did not intend. If you expect this kind of difference, raise oracle.fail_on.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/oracle](/docs/concepts/oracle) |

## Agent incident replay

### AF-RPL-001

The replay could not get its evidence ready: {detail}

**What to do.** Fix what the message names, then run the replay again. There is no replay result yet.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/agent-replay](/docs/guides/agent-replay) |

### AF-RPL-002

The replay has no clear result: {detail}

**What to do.** Read the replay report and clean up any app copies it lists as pending. Then run the replay again.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/agent-replay](/docs/guides/agent-replay) |

### AF-RPL-003

Your changed agent did not produce the result the saved test expects.

**What to do.** Read the agent's result in the report and fix the agent. Then run 'af replay' again with the same test case.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/agent-replay](/docs/guides/agent-replay) |

## Runtime

### AF-RUN-001

The command '{command}' is not available in this version of af.

**What to do.** Run 'af --help' to list the commands, and 'af version' to see your version. 'af update' installs the newest version, which may have more commands.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/cli](/docs/reference/cli) |

### AF-RUN-002

Docker could not be reached at {endpoint}.

**What to do.** Start Docker, then run 'af doctor' to check it. On macOS, start Docker Desktop.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-003

Another Antifailure process holds the lock for this branch (process {pid}, since {since}).

**What to do.** Wait for it to finish, or stop it and run 'af down' to clean up.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/journal](/docs/concepts/journal) |

### AF-RUN-004

Service {service} did not become ready within {timeout}.

**What to do.** The last log lines are above. Check the health path {health} and the port the service binds.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-005

Service {service} exited with code {code} during startup.

**What to do.** The last log lines are above. Run 'af logs {service}' for the full output.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-009

No free port was found in the range {range} to publish the app copy on.

**What to do.** Free a port in that range, or set AF_PORT_RANGE_START to the first port of a range that is clear.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-010

Writing to {path} failed because the disk is full; {needed} is required.

**What to do.** Free space on the volume holding {path}, then run the command again.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-011

The cleanup log at {path} was damaged. Antifailure moved it to {backup} and started an empty one, which does not know about app copies that are already running.

**What to do.** Run 'af env list' to see what is still running, and remove an app copy with 'af down --branch your-branch'. Then check your database provider for leftover branches.

| | |
| --- | --- |
| Exit code | `0` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/journal](/docs/concepts/journal) |

### AF-RUN-020

Docker has no room left for the app copy: {detail}

**What to do.** Run 'docker system prune' or raise the disk limit in Docker's settings.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-030

The app copy was not completely removed. Resources left: {count}.

**What to do.** Fix the reason given for each one, then run 'af down' again.

| | |
| --- | --- |
| Exit code | `10` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/journal](/docs/concepts/journal) |

### AF-RUN-040

The app copy could not be started: {detail}

**What to do.** Run 'af doctor' to check your setup, then 'af down' to remove anything left behind.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-041

The services depend on each other in a cycle: {cycle}

**What to do.** Remove one of the depends_on entries; a cycle has no order that can start.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-RUN-042

Service {service} depends on {missing}, but antifailure.yaml has no service with that name.

**What to do.** Add a service called {missing}, or correct the depends_on entry.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-RUN-043

This Kubernetes cluster could not be shown to block the app copy's network traffic: {detail}

**What to do.** Use a cluster whose network plugin (CNI) enforces NetworkPolicy, then run 'af up' again. Some plugins accept a policy and do not enforce it.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/kubernetes-runtime](/docs/guides/kubernetes-runtime) |

### AF-RUN-044

The runtime this app copy uses does not support that: {detail}

**What to do.** Use a runtime that supports it, or run the command on an app copy started by one that does.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/kubernetes-runtime](/docs/guides/kubernetes-runtime) |

### AF-RUN-045

Antifailure did not create the {kind} {name}, so it was left alone.

**What to do.** Remove it yourself if you do not need it, or use a different app copy id. 'af env list' shows the app copies Antifailure created.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/kubernetes-runtime](/docs/guides/kubernetes-runtime) |

### AF-RUN-046

AF_PORT_RANGE_START is set to {value}, which is not a port number.

**What to do.** Set it to the first port of a free range, between {limit}, or unset it to use the default.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-047

There is not enough room for the CPU or memory that antifailure.yaml asks for: {detail}

**What to do.** Lower resources.cpu or resources.memory for the services named, run fewer app copies on this machine, or use a larger machine.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-RUN-048

The image for the network proxy could not be downloaded or built: {detail}

**What to do.** If this machine is slow, set AF_PROXY_IMAGE_TIMEOUT higher. You can also set AF_PROXY_IMAGE to an image you host, so nothing is built here.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-049

The {emulator} emulator started but did not accept connections at {address} within {timeout}, so the app copy was removed: {detail}

**What to do.** Run the image yourself and time how long it takes to listen on {address}. If it needs longer than the default, raise AF_EMULATOR_READY_TIMEOUT. If the container exits, check its command and whether it needs another container.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-050

antifailure.yaml has no service called {service}. Its services are {declared}.

**What to do.** Use one of those names, or run 'af logs' with no name to read every service.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-RUN-051

{service} is {what}, not a service, so 'af logs' has no output to show for it.

**What to do.** Run 'af logs' with no name to read every service: {declared}. Connection errors and failed migrations appear there.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [reference/manifest](/docs/reference/manifest) |

### AF-RUN-052

The app copy's network could not be created, because Docker has no free address range: {detail}

**What to do.** Run 'af env prune --orphaned' to list Antifailure app copies that nothing uses, then 'af env prune --orphaned --yes' to remove them. 'af doctor' counts them too. This never touches networks from other tools. If those use up the ranges, list them with 'docker network ls', or widen default-address-pools in Docker's daemon settings.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/local-runtime](/docs/guides/local-runtime) |

### AF-RUN-053

antifailure.yaml has no scheduled route called {service}. Its scheduled routes are {declared}.

**What to do.** Use one of those names. 'af cron list' shows the schedule, method and path of each.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/webhooks](/docs/guides/webhooks) |

### AF-RUN-054

The scheduled route {service} could not be called: {detail}

**What to do.** Run 'af cron list' to see what each route calls and what is stopping it. A route needs a running web service. Name it in depends_on if you have more than one, and start it with 'af up'.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [guides/webhooks](/docs/guides/webhooks) |

### AF-RUN-055

The scheduled route {service} was called, but it did not answer as expected: {detail}

**What to do.** Read the response above and the service's output in 'af logs'. Fix the route, then call it again.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/webhooks](/docs/guides/webhooks) |

### AF-RUN-056

Antifailure does not use its own state in {path}, because {why}.

**What to do.** {next}

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/journal](/docs/concepts/journal) |

### AF-RUN-057

{what} belongs to another checkout, {folder}. Antifailure left it alone.

**What to do.** Run 'af down' in that folder to remove it. To run both at the same time, give this project another name in antifailure.yaml or use another branch.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/journal](/docs/concepts/journal) |

### AF-RUN-058

Antifailure cannot find the checkout that made {what}: {why}. It was left alone. If it is yours, run 'af down --take-over' to remove it.

**What to do.** Once it is removed, 'af up' starts a new one.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/journal](/docs/concepts/journal) |

## Scheduling

### AF-SCH-001

No place to run this app copy meets the requirement {requirement}.

**What to do.** Add a target with that tag under runtime.targets, or relax runtime.requires. Nothing was created.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [enterprise/runtimes](/docs/enterprise/runtimes) |

### AF-SCH-003

None of the places in runtime.targets could run this app copy: {detail}

**What to do.** The message says why each target was refused. Fix the one you expect to work, or add another. Nothing was created.

| | |
| --- | --- |
| Exit code | `5` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [enterprise/runtimes](/docs/enterprise/runtimes) |

## Secrets

### AF-SEC-001

antifailure.yaml needs the variables {names}, but no configured source has them.

**What to do.** Add them to one of the searched sources: {sources}.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-002

{source} rejected its credential, even after one refresh: {detail}

**What to do.** Create a new credential and store it where {source} reads it. Retrying will not help, because the current one is revoked or wrong.

| | |
| --- | --- |
| Exit code | `4` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-003

The value of {name} looks like a live credential, but {name} is set up for sandbox use.

**What to do.** Set {name} to a sandbox credential. Never put a live key in an app copy.

| | |
| --- | --- |
| Exit code | `6` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-004

The encrypted local secret store has no passphrase. No system keyring answered and AF_SECRET_PASSPHRASE is not set.

**What to do.** Set AF_SECRET_PASSPHRASE, or store the passphrase in your system keyring if your system has one. There is no default passphrase.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-005

The variable {name} could not be looked up: {detail}

**What to do.** Fix the source named in the message, or export {name} in this shell. The shell is checked first.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-006

The credential stored in {location} is not in a format Antifailure can read: {detail}

**What to do.** Run 'af login' to replace it. If another tool or a manual edit wrote that file, move it aside first.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/signing-in](/docs/guides/signing-in) |

### AF-SEC-007

The sandbox credential {name} needs more than one value, because {services} declare it with a scope or from different places. An app copy can hold only one value per credential.

**What to do.** Give every service that declares {name} the same source and no scope. All services in the app copy share this value when they call that provider.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [guides/secrets](/docs/guides/secrets) |

### AF-SEC-010

The certificate for the app copy could not be made: {detail}

**What to do.** Run 'af doctor' to check the runtime, then start the app copy again.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/egress](/docs/concepts/egress) |

## Workloads

### AF-WLD-001

There is no workload type called {kind}.

**What to do.** Use one of {known}, spelled exactly like that.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-002

The {kind} workload type cannot set {knobs}.

**What to do.** Remove it from the workload version. The command this workload runs has no flag for it.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-003

{value} is not a valid value for {knob}: {detail}

**What to do.** Correct the value in the workload version, then run it again.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-004

The {kind} workload type must name what it runs: {detail}

**What to do.** List the scenarios or goals to run, using their names from antifailure.yaml.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-010

The exploration {exploration} cannot be turned into a task (workflows in antifailure.yaml): {detail}

**What to do.** Choose an exploration that reached its goal. A blocked one has no steps to save.

| | |
| --- | --- |
| Exit code | `3` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-011

These two workload results cannot be compared: {detail}

**What to do.** Compare two runs of the same type of workload.

| | |
| --- | --- |
| Exit code | `2` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-012

The workload found a failure: {detail}

**What to do.** The result above names what failed and has a command to reproduce it.

| | |
| --- | --- |
| Exit code | `8` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-013

The workload checked nothing: {detail}

**What to do.** Read the result above. It says which routes were refused, or which name in your selection does not exist.

| | |
| --- | --- |
| Exit code | `7` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-014

The workload did not finish: {detail}

**What to do.** Run it again, or raise the deadline. If you asked for the app copy to be removed after the run, it was.

| | |
| --- | --- |
| Exit code | `9` |
| Retryable | Yes. The engine retries automatically where it can. |
| More | [concepts/workloads](/docs/concepts/workloads) |

### AF-WLD-015

Antifailure could not write the result file at {path} ({detail}).

**What to do.** Choose an existing folder where you can create files.

| | |
| --- | --- |
| Exit code | `1` |
| Retryable | No. Retrying the same operation unchanged will fail the same way. |
| More | [concepts/workloads](/docs/concepts/workloads) |

