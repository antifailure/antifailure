---
title: The trust boundary
description: What the engine sends a control plane, field by field, what never leaves the machine at all, and the four places the boundary is thinner than the marketing says.
sidebar:
  order: 2
---

The product is sold on one claim: production data stays inside your boundary,
and a control plane receives evidence rather than records. This page is the
code behind that claim, written so a reviewer can check it instead of accepting
it. Every assertion names the file it came from.

It holds on the paths that matter most and it does not hold everywhere. Four
places carry more than the word evidence suggests, and they are named in
[Where the claim is thinner than it sounds](#where-the-claim-is-thinner-than-it-sounds)
rather than left for a reviewer to find.

## The picture

```
┌─ YOUR BOUNDARY ────────────┐
│ your laptop, your own CI   │
│ runner, or your cluster    │
│                            │
│ production database        │
│   │ read by af, from here  │
│   ▼                        │
│ af, the engine             │
│   │ mask, then verify      │
│   │ against one type list  │
│   ▼                        │
│ the golden: a masked image │
│ on this machine's Docker   │
│ daemon, and nowhere else   │
│   │ branch                 │
│   ▼                        │
│ the twin: your services,   │
│ on a network that has no   │
│ route to the internet      │
│   │                        │
│   ▼                        │
│ af-proxy: the only way out │
│   │                        │
└──┬─────────────────────────┘
   │ nothing dials in. every
   │ arrow starts here, over
   │ HTTPS with a bearer token
   │
   │ 1 events
   │ 2 the check report
   │ 3 model prompts, opt in
   ▼
┌─ VENDOR BOUNDARY ──────────┐
│                            │
│ the control plane, which   │
│ is app.antifailure.dev     │
│ unless you run your own    │
│   │                        │
└──┬─────────────────────────┘
   │ 4 a workflow_dispatch: a
   │   request to GitHub, not
   ▼   a connection to you
┌─ GITHUB ───────────────────┐
│                            │
│ which starts af again      │
│ inside your boundary, at   │
│ the top of this diagram    │
│                            │
└────────────────────────────┘
```

## What crosses, and what proves it

A verdict per category, and the file to read. Everything below the table is the
detail behind a row.

| What | Crosses? | Where to check |
| --- | --- | --- |
| Production rows | No | `engine/internal/db/pgcopy/pgcopy.go` |
| The golden | No | `engine/internal/db/docker/docker.go` |
| Credentials | No | `engine/internal/redact/redact.go` |
| Run recordings | Opt in | `engine/internal/env/evidence.go` |
| Table and column names | Yes | `engine/internal/env/golden.go` |
| Rows per table | Yes | `engine/internal/env/golden.go` |
| Repository and branch | Yes | `engine/internal/env/identity.go` |
| Build output | Yes | `engine/internal/build/docker.go` |
| Route paths | Yes | `engine/internal/workload/result.go` |
| The reproduce command | Yes | `engine/internal/workload/result.go` |
| Rows returned by an invariant | Local only | `engine/internal/report/report.go` |
| Unmasked production values | Possible | `engine/internal/masking/unknowntext.go` |
| Twin page text | Opt in | `runner/src/model.ts` |
| Traces | Opt in | `engine/internal/telemetry/otel.go` |
| Analytics, crash reports | None | no client exists |

## What never leaves the machine

Three of those rows say no, and each is a different mechanism rather than the
same promise repeated.

**Production rows.** The engine connects to production from the machine it runs
on, copies it, and masks the copy. Nothing may read the copy until a scan has
read it back and found nothing, because `verifyDatabase` refuses to publish a
golden whose report is not clean. An unpublished golden cannot be branched, so
no environment can hold one.

Read the scope of that scan rather than the word clean, because it is narrower
than it sounds in two directions. It samples rows, up to a per-column limit the
attestation records beside the result. And it looks for patterns: an email
address, a card number, a key. A name, a street or a sentence that somebody typed
matches none of them.

So the scan does not stand in for a masking rule. See
[masking and its check are not equals](#masking-and-its-check-are-not-equals).

**The golden itself.** It is an image committed to the local Docker daemon.
Nothing pushes it. The provider's own words for an empty listing are that there
are no golden versions "on this daemon", which is the whole scope of where one
ever is.

**Connection strings and credentials.** Every connection string is registered
with the redactor at the moment it is obtained, in `branchFrom`, rather than
wherever somebody remembered to. A model key you keep on your own machine is
never sent to a control plane, and a control plane token is read only from the
environment: `TokenFromEnvironment` is deliberately the only source, so that
there is no path by which this code could write one into a file in your
repository.

## Run recordings, when an organization turns them on

The runner records a video, a Playwright trace and a screenshot for each
workflow it drives. They stay in the environment's artifacts directory unless
two things are both true: the run reports to a control plane, and the
organization has turned on artifact storage. Each side refuses on its own.

**The control plane refuses until somebody decides.** Storage is off for every
organization, including one that existed before this was built.
`web/packages/db/migrations/0052_the_evidence_nothing_uploaded.sql` adds the
switch with a default of false, and the upload route in
`web/apps/api/src/artifacts/routes.ts` answers 403 before it reads a byte of the
body. Only an owner or an administrator can turn it on, from Settings in the
console, and every change goes to the audit log with what it was before.

**The engine can refuse whatever the organization decided.** A run started with
`AF_ARTIFACTS=local` sends nothing and says so in its report. That is for a
machine whose recordings must never leave it, whoever administers the
organization.

**A fork sends nothing.** The code of a pull request from a fork decides what its
pages show, so its recordings stay on the machine that ran them, also when a
maintainer let it run.

**Only files the run made are sent.** The paths come from the runner's report,
and a report is a file on disk. `collectEvidence` sends a path only if it
resolves, symlinks and all, to a regular file inside this environment's
artifacts directory, so a path in a report that named a key file is refused
rather than uploaded. A video or a trace may be at most 64 MiB and a screenshot
8 MiB. The control plane checks the declared type against the file's own first
bytes, and the SHA-256 against the body it received.

**Where they are kept.** By default, in the control plane's own Postgres database, in an
`artifact_chunks` table, so a database backup holds them too. The table is under
the same row-level security as every tenant table. The installation operator's
read role, `antifailure_admin`, is granted read on every table by default and
has that grant revoked on this one: it can read that an artifact exists, its
size and its hash, and not its contents.

With `AF_ARTIFACT_DIR` set, new recordings go to a directory outside the
database. Restrict access to the share and its backups. Anyone with file
access can read recordings without going through the console. Deleting an
organization removes its files. Copies in backups remain until they expire.

**How long.** 30 days unless the organization chooses between 1 and 365. The
expiry is computed by the database's clock when the file is stored, so a change
applies to files stored after it. Once it passes the file is not served, and a sweep deletes the bytes. The row stays, marked dropped, so a run's page
lists the recording as dropped rather than as never made.

**Who can open one.** A signed-in member of the organization who can view
environments. The link in a pull request comment, **Watch it happen**, leads to the
same check, and the comment itself holds no picture and no video. A request for another organization's artifact is answered as if
it did not exist. The file is served with `Content-Security-Policy: default-src
'none'; sandbox`, `X-Content-Type-Options: nosniff` and `Cache-Control: private,
no-store`, so a recording cannot run script on the console's origin and is not
kept by a shared cache.

**What a recording holds.** Whatever the application showed the runner. The
runner drives the twin, which is masked, so a recording carries what the masked
copy displays. It inherits the limit in
[masking and its check are not equals](#masking-and-its-check-are-not-equals):
a page that renders a column kept by a rule, or a number or a date, shows its real
value, and the video and the screenshot show it too.

## The direction of every connection

Reviewers ask this first, so it is first.

The engine dials out and nothing dials in. `controlplane.New` refuses to build
against any address that is not `https`, other than `localhost`, so a token is
never sent in the clear. It authenticates with a bearer token in an
`authorization` header, not a client certificate, so this is ordinary TLS
rather than mutual TLS. Worth knowing before somebody writes down the stronger
of the two.

The control plane's own comment on the ingestion endpoint says what it assumes:
the events arrive from "developer machines and CI runners that the control plane
cannot reach and does not trust". That is the architecture rather than a
courtesy. `web/apps/api/src/ingest.ts` treats duplicates, reordering and bursts
as the normal case because a sender it cannot reach cannot be asked to behave.

Two things look like inbound paths and are not.

**Starting a hosted run.** A button in the console does not run anything. It
asks GitHub to dispatch a workflow in your own repository, on your own runners,
and GitHub reads the trigger declaration from your default branch. The control
plane needs `actions: write` on a GitHub App installation to do it and nothing
else. `examples/github-workflow.yml` is the file that has to be there, and
`web/apps/api/src/auth/github.ts` enumerates every way GitHub refuses.

**Cancelling one.** There is no command channel. A running engine heartbeats
once a minute, and the answer to that heartbeat carries whether somebody has
pressed cancel. The pause between pressing and stopping is that minute, and it
is the price of having no inbound socket. `engine/internal/controlplane/workloads.go`
says so at the type.

Even the run identifier travels this direction. A dispatch cannot carry an
undeclared input, so the engine claims the run waiting for its environment
rather than being told which one it is.

## What travels on the event stream

Attaching the control plane sink is the whole of the decision, and it is made in
one place. `engine/internal/telemetry/telemetry.go` calls `bus.AddSink` with the
control plane sink and no filter. Every event the engine emits is therefore
offered to it.

That has a consequence worth stating plainly. `engine/internal/controlplane/sink.go`
maps the engine's event names onto the control plane's, and an unmapped type is
sent unchanged so that an older control plane can ingest a newer engine. What
crosses is bounded by what the engine emits, not by the list the control plane
publishes.

Field by field, for the events the engine actually emits today:

* **Environment lifecycle.** The repository as `owner/name`, the project's name in
  its manifest, the branch, the pull request number, and the lifetime the manifest declares. The preview URL
  is carried as text and is stored as text. Nothing in the control plane fetches
  it.
* **Goldens.** The version identifier, whether it was verified, a digest of the
  masking rules, the size in bytes, when it was made, and the signed attestation.
  The attestation carries counts and a signature, and its report carries no
  findings, because a golden whose scan is not clean is refused before it can be
  published at all.
* **Masking.** A plan event carries counts of tables and columns. A progress
  event carries one table's name and its row count. A finding carries the
  detector, the schema-qualified table, and the column. The value is not on the
  event.
* **The history of each check.** One event when `af ci` begins and one when it
  ends. Both say what started the run and which commit was checked out. The
  second names every workflow, invariant, check and finding, says if it
  passed, and lists the pages and parts of the run that were looked at. It
  carries the title of a finding and the page, table, column, route, host or
  button it is on. A check with no answer carries the reason, shortened. An
  invariant with no answer carries a fixed sentence and not the database's
  message. No rows cross here. Before it writes the report, the run sends the same list to `/v1/checks/compare` and
  is told which problems are new.
* **Builds.** One event per line of build output. The line is redacted where it
  is read, in `engine/internal/build/docker.go`, and redacted again on the way
  to the wire.
* **Egress decisions.** The host and the mode.
* **Workload results.** The result document, minus its largest field. `native`,
  the engine's own untranslated result, is deleted before the payload is built,
  because the control plane declined to store it. What is left is the
  measurements, the per-route numbers, the threshold verdicts, the evidence
  locators, and the command that reproduces the run.

## The check report is a second channel

The event stream is what the engine did. The report is what it concluded, and it
travels separately.

The `--report-json` flag on `af ci` writes the run document, and `--report`
writes the same run as the Markdown comment a person reads. The workflow trades the job's
identity for a credential good for one commit and posts both to `/v1/pr/report`.
The control plane reads the JSON for its counts, the environment name, the URL
and the duration, and keeps none of the rest. It does store the Markdown,
truncated, on the generation row, and it publishes it as a check run and a
comment on your pull request.

For a data rule, the report gives the name and the result. If a query
returns rows, it gives the count or a lower bound. The engine keeps up to
five rows locally. It leaves the rows, descriptions, column names and database messages
out of both report files, the job summary and the result a coding agent
receives. A query that could not run still carries a message from the
engine, so the control plane can tell it apart from a broken rule.
For a service that [crashed](/docs/concepts/crashes), the report gives the rule, the
service, the exit code and a count. It leaves out the lines that the service wrote.
The [CI markers](/docs/guides/invariants#what-ci-prints) also turn on these limits for job logs.

To see the rows, check out the commit and run `af ci` locally. To save
the local result, run `af ci -o json > local.json` instead. Keep that file
private. A new run can see different data. Earlier engines could send
rows in both files. Updating the control plane alone does not change
what an older engine sends or remove earlier comments.

## Redaction is a credential control, not a privacy control

Everything that leaves passes through one function. `scrub` in
`engine/internal/controlplane/client.go` walks every payload string in a batch,
and its comment says why it lives there rather than at the call sites: both the
live path and the spooled path go through `Send`, and a call site somebody
forgot is how a secret reaches a log.

What it removes is credentials. `engine/internal/redact/redact.go` runs two
kinds of rule: patterns for shapes that are recognisable without knowing the
value, and exact matches for values the secrets subsystem actually loaded, in
plain, base64 and percent-encoded forms.

It does not remove personal data and it does not claim to. A name in a build
log is a name in a build log. The control that keeps personal data out of the
twin is masking, which happens before anything reads the copy. A scan reads the
masked copy back before a golden may be branched, and that scan is a check on
the masking rather than a second, independent one.

## Where the twin runs

On the machine that ran `af`. Locally that is Docker on your laptop; in CI it is
Docker on your own runner; the Kubernetes runtime uses the context in your own
kubeconfig.

The services sit on a network created with Docker's `internal` flag, which
`engine/internal/runtime/local/network.go` picks deliberately: turning off IP
masquerading looks equivalent and is not, because Docker Desktop translates the
traffic again at the virtual machine's gateway. That was measured rather than
assumed, and the test that measures it is in the same package.

If you use a hosted database provider, the branch is created in your own account
with your own API key. `engine/internal/db/neon/neon.go` requires the key and
has no other source for one.

## The engine is not inside the egress policy

A reviewer reading [Egress](/docs/concepts/egress) will ask whether
`default: block` stops the engine reporting. It does not, and the reason is
structural rather than an exemption.

The policy governs traffic through the sidecar. The sidecar is reachable because
the services are on a network with no other route out. `af` is not on that
network. It is a process on the host, so its call to a control plane is not a
request the policy ever sees.

Say it the other way round and it is the same fact. Nothing you write in the
manifest turns the control plane sink off. Not setting a token does.

## Model calls

With no key set, the planner is deterministic and nothing is sent anywhere. That
is the default and `runner/src/model.ts` returns no configuration when neither
key is present.

With a key, there are two arrangements and they have different boundaries.

**Your key, from your machine.** The runner calls the provider directly. The
prompt is the workflow description, the page address and title, the field and
control names, and up to 4,000 characters of the page's visible text. The raw
HTML is never in it, which `runner/src/model.ts` states as a design property
rather than an accident.

**A key you store with the control plane.** Point `ANTHROPIC_BASE_URL` at the
control plane and the call goes through it, which is how a spend cap becomes a
cap on anything. The key never leaves that process and the plaintext exists for
one outbound request. `web/apps/api/src/providers/proxy.ts` logs no body. It
does handle one, and that is the point of naming this path: the prompt described
above passes through vendor-operated memory on its way to the model provider.

A `synth` rule takes the same route from the sidecar. It carries the form of one
outbound request: the host as your manifest writes it, the names of fields and
the words of the path that your code writes, and the kind of each value. No value
is in it, except short ones of ten fixed fields such as `action` and `type`, when
your code writes them too. See [what the model is told](/docs/guides/synth#what-the-model-is-told).

The code reviewer sends source code, from `af ci` and from the `review_change` tool.
It carries the changed files, whole or in part, and the lines that the change takes
away, with a mark such as `[hidden-1]` in place of each value that looks like a key, a
token or a password. Files made to hold secrets, such as private keys, `.npmrc` and the
key file of a service account, are not sent. A `.env` file is sent when the change did
more than write or remove plain secrets in it. Then switches and numbers such as
`AUTH_DISABLED=true` are shown, and every other value is hidden. The report names the
lines that were hidden and the files that the reviewer left out. When a value that can be
a secret was hidden on a line that the change wrote, that line could not be reviewed, so
the change is not called ready. In source code, a hidden value that is only the name
under which the code looks up a secret, a message such as `Password is required`, or the
`...` of an example is named and holds nothing. Nor does the name of a kind of value in a
list such as `["password", "token", "secret"]`, or, in any file, a password of letters
only in the address of a database on `localhost`. A plain secret in a file of settings
holds nothing either. A secret on a line that the change takes away is hidden and named
as well, and it holds the change only when nothing else is left of the line. A secret
that looks like ordinary text can still pass, so keep secrets out of the code.
With no model key the reviewer does not run.

## Telemetry, analytics and crash reporting

There is none in the product, there is now PostHog on the marketing website, and
the two are different claims about different code. This section used to make the
first one and let a reader take it for the second.

**The product sends nothing, and the sweep rather than the assurance is the
evidence.** Search the engine, the runner, the command line and the control
plane for PostHog, Sentry, Plausible, Google Analytics, Mixpanel, Amplitude,
Datadog and Bugsnag and what comes back is test fixtures and an egress rule
example. There is no client for any of them. The engine has no version check and
no update ping: the only external address in the command line code is a control
plane, and the only other addresses are documentation links printed inside error
messages. Nothing here reports a crash to anybody.

The marketing site embeds one other third party and it is named for the same
reason: the contact page loads cal.com's booking widget when a reader scrolls
near it, and that iframe reports its own errors to a Sentry host. It is
cal.com's document on cal.com's origin, not a client in this repository, and it
is written down because a reader's browser opens the connection either way.

**The marketing website at antifailure.dev does send, to PostHog Cloud US, for
product analytics and session replay.** The privacy page names PostHog, Inc.
as the processor and writes the categories out: page addresses and titles, the
referrer, scroll depth, autocaptured clicks and form submissions, browser,
operating system, device type, screen size, language and timezone, and a session
recording. The raw user agent string is stripped before anything is sent, which
`www/lib/bots.ts` had already made a published promise about for the first party
counter. What a session recording holds is the structure and styling of a page,
cursor movement, clicks and scrolling, with
every input value masked in the browser before it is sent, so the careers form
and the enterprise contact form record fields filling up with asterisks and not
the name, work email, company or message typed into them. No cookie is set and
the identifier expires with the tab. A reader whose browser sends Global Privacy
Control or Do Not Track, or who has switched measurement off on the privacy
page, never fetches PostHog's code at all: the refusal happens before the
library is loaded rather than after, so there is no recorder that read the page
and was then stopped. `www/lib/posthog.ts` is the whole of the configuration and
states the same list.

**The proxy in front of it is transport and it is not a boundary.** The browser
sends to an endpoint this project runs at `app.antifailure.dev` rather than to a
`posthog.com` host, and that changes the destination the browser connects to,
not who receives the data: PostHog, Inc. receives every event, every
autocaptured interaction and every recording either way. Written down in these
words because a network capture showing no vendor host would make the opposite
claim look verified. What the arrangement does buy is that a content blocker's
vendor list does not match the request, so the measurement is not silently half
missing, and that the reader's IP address is not forwarded, so PostHog never
receives one and the geography on those dashboards describes a datacenter. It is
the same site and not the same origin: the marketing site is a static export
with no server of its own, so the endpoint lives on the control plane.

**Agentrail, for how AI agents find and use the product.** The marketing site
bundles `agentrail-browser` behind the same switch as PostHog, so a reader who
sends Global Privacy Control or Do Not Track, or who switched measurement off,
never loads it. For everybody else it sends a page load's address without its
query string, the time, the browser identification string, and the method,
path, status and duration of the site's requests to itself, and it sets one
cookie, `agentrail_session`, which ends after thirty minutes idle or a day after
it began. It records no typing, clicks, scrolling or page content. Unlike the
counter and PostHog it does not skip a browser driven through WebDriver, because
an agent driving a browser is what it is for; every signal a person sends still
stops it. The hosted
control plane also reports to Agentrail when `AF_AGENTRAIL_SECRET` and
`AF_AGENTRAIL_HASH_KEY` are set, and only for an allowlist of request paths:
signing in, the OAuth and device authorization routes, and the hosted MCP
endpoint. For those it sends the path, status and user agent, a keyed hash of
the signed in user's id, and an MCP call's method, tool name and client name.
Never a tool's arguments or results, a request or response body, and never a
path outside the allowlist, which is where organization and repository names
live. `web/apps/api/src/analytics/agentrail.ts` holds the allowlist and a test
holds it to what reaches the collector. A self-hosted control plane sends
nothing, because nothing sets those variables for it.

**Why that changes nothing about the boundary this page is about.** A person
reading a web page is not a run. No account, organization, repository, policy,
run, audit entry, check report, event stream or piece of a customer's production
data reaches PostHog, because nothing that handles any of those calls it, and
Agentrail receives a keyed hash of who signed in and the name of an MCP tool
they called, never what the call carried. The
website and the product share a repository and a domain and nothing else, and
every claim above about what never leaves your machine is a claim about the
engine and the runner, neither of which has an analytics client to leave it
with.

`engine/internal/detect/thirdparty.go` lists PostHog's hosts, and that is
unrelated and stays unrelated: it is this PRODUCT detecting third party
analytics inside a CUSTOMER's application so the egress firewall can block it.
It was correct before this change and it is correct after it.

OpenTelemetry tracing is off unless `OTEL_EXPORTER_OTLP_ENDPOINT` or its traces
variant is set. `engine/internal/telemetry/otel.go` returns a no-op tracer
otherwise, and when it is on the collector is one you named and one you run.
Span attributes are built in a single function from events that are already
redacted, and a test asserts that no other package in the engine imports the
tracing API.

## Where the claim is thinner than it sounds

Four limits matter when you decide which data to use in a run.

**Schema is not a secret in this design.** Table names, column names and row
counts cross on ordinary masking events. For most buyers that is uninteresting.
For a buyer whose schema is itself confidential it is the answer to a question
they were about to ask, so it belongs here rather than in a footnote.

**Build output crosses in full.** Every line, one event each. It is redacted for
credentials at two writers and for nothing else. A build that prints a customer
identifier prints it into the event stream.

**The set of what crosses is open by construction.** An unmapped event type is
forwarded rather than dropped. That is deliberate and it is documented, and it
means a future event carrying more than these does so without any gate objecting
that the boundary moved.

### Masking and its check are not equals

Antifailure only scrambles plain Postgres text in place when a sample
looks like codes. At least 30 rows must contain text. At least 98% of
those values must contain a digit and no spaces. A reader can still see the length,
punctuation and which rows are equal. Signs and leading zeros stay visible.
Punctuation alone can stay unchanged.

A reader who knows the possible answers can sometimes guess the original.
For example, yes is longer than no. Even answers of equal length can be
recognizable by how often they occur. The planner checks for short lists
and frequent answers. It also checks column names against a fixed list
of sensitive words, mostly in English. A sample can miss a value and
the list can miss a name. The checks also apply to saved shape rules.
Only foreign keys and explicit links share a shape mapping.
Even made up prose keeps the length. To empty a nullable column, set
`transform: nullify` in its rule and refresh the copy.

The [masking page](/docs/concepts/masking#columns-with-no-rule) lists the
defaults for other types. If a text column has no safe replacement, the
plan names it and stops. A running environment keeps its old database
until you replace it.

Five things still leave production as they are:

* A column you keep with a `preserve` rule.
* Numbers, dates, times, booleans and UUIDs.
* Enum values, and text under a `CHECK` that lists the allowed values. Those come
  from your schema.
* The migration names in a migration tool's own table, and a time zone, locale,
  currency or country code whose sampled values are all real ones.
* Types that hold neither text nor a plain number, such as a point on a map, a
  range or a vector. The plan counts them as copied unchanged and names each one.

The verification scan then reads the golden back and refuses to publish it if a
detector finds anything. It reads every type that has a text form, including the
ones above, and decodes `bytea` where it is UTF-8. It is a weaker control than the
default in front of it: it finds a value with a known shape, in the rows it
sampled. An unmasked column of names or messages passes it.

## What this page does not prove

Four limits, so that nobody quotes this for more than it says.

It is a reading of the source at one commit. It says what the software does. It
says nothing about how any particular deployment is configured, what the hosted
instance retains, or for how long. For the hosted instance, the
[privacy notice](https://antifailure.dev/privacy) is the companion document and
it is built the same way, from the code that talks to each vendor.

Exact redaction covers values the engine loaded. A credential that the secrets
subsystem never saw is caught only if it matches a pattern rule, and the pattern
rules cover known provider shapes rather than everything.

Clean is a statement about what the scan read. It read a bounded number of rows
per column, and it looked only for values with a known shape. It is evidence
that no such value was left in what it read, and it is not a proof about the
whole database.

The engine does not check itself for the property this page describes. Nothing
compares what a release sends against the list here, so keeping it true is a
review discipline rather than a gate. The gaps above were each found by reading
the code or by running it on somebody else's application, and each of them was
green in every check at the time. This page itself said that every text column
was covered while the ones that cannot hold null were copied.

Related: [egress](/docs/concepts/egress),
[masking](/docs/concepts/masking),
[verification](/docs/concepts/verification),
[what a control plane adds](/docs/getting-started/hosted),
[releases and how to verify one](/docs/security/releases).
