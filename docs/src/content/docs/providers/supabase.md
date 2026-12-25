---
title: Supabase
description: Using Supabase as the database provider, what a branch really is, and what it costs.
sidebar:
  order: 4
---

A Supabase branch is a whole separate project: its own Postgres, its own API
keys, its own storage. That makes environments genuinely isolated from each
other and from production, and it makes them empty. Supabase creates a branch
with no data on purpose, so this provider copies the golden's rows into it.
Branch time is therefore the time to copy your data, not a constant.

An environment connects with the password Supabase reports for its own branch,
and its connection can only go to that branch's address. The pooler's address
serves other projects too and tells them apart by the user name, so there the
branch's password is what protects production.

That is the trade against [Neon](/docs/providers/neon), where branches share storage
with their parent and branch time is flat. Choose Supabase when your application
already lives there, because an environment that is a real Supabase project has
the Auth, Storage and Realtime services your application is calling.

## Configuration

```yaml
database:
  provider: supabase
  version: 17
  project: abcdefghijklmnopqrst
  api_key_env: SUPABASE_ACCESS_TOKEN   # the default; name a different variable if you use one
  max_branches: 5
```

`project` is the project reference branches are created in, the twenty character
string in your dashboard URL. It is not a secret, so it lives in the manifest.
The token is, so the manifest names the variable that holds it and never the
value.

Branching requires a paid plan. `version` may be 15 or 17; anything else is
refused before a branch is created, with a message naming what would work.

### The token is account wide

Supabase has no per project Management API credential. A personal access token
reaches every project in every organisation you belong to, so treat it as one:
keep it in the secret store rather than a file, and revoke it when a machine is
finished with it.

The containment is in this provider rather than in the credential. Every call
names the configured project, and the only branches it will read, write or
destroy are those whose names carry its own prefixes and that are not the
project's default branch. That last exclusion is load bearing and is explained
under [What it creates](#what-it-creates).

Point it at a project that holds nothing else.

### When the token is refused

Supabase answers 401 whether the token is revoked, expired, mistyped, or absent,
and the message it returns for a string that is not a token at all is "JWT could
not be decoded" rather than anything about authorization. So the provider says
which credential was refused and where to issue another one instead of passing
the status through, and it does not ask again: the same token cannot be accepted
on a second attempt, and retrying turns an instant failure into a slow one.

A token that is valid but cannot see the project is a different answer, 404, and
it reads as a project that is not there rather than a credential that was
refused. If every call reports a missing project, check `project` before you
reach for a new token.

## What the application is given

A branch is a whole project, so it has an API address and API keys of its own,
and a Supabase application reads those from variables beside its connection
string. Until this was built, an environment was told only the connection
string. The address and the keys came from wherever the rest of its variables
come from, which is your secrets, and your secrets hold production's. The
application's `DATABASE_URL` pointed at its branch while supabase-js signed
users in, uploaded files and ran its REST calls against the production project.

So when an environment comes up, the provider reads the branch project's
address and keys from the Management API and every service is given them,
under every name an application conventionally reads:

| Holds | Variables |
| --- | --- |
| The branch's API address, `https://<branch ref>.supabase.co` | `SUPABASE_URL`, `NEXT_PUBLIC_SUPABASE_URL`, `VITE_SUPABASE_URL`, `PUBLIC_SUPABASE_URL`, `EXPO_PUBLIC_SUPABASE_URL` |
| The key a browser may hold, the legacy anon key first | `SUPABASE_ANON_KEY`, `NEXT_PUBLIC_SUPABASE_ANON_KEY`, `VITE_SUPABASE_ANON_KEY`, `PUBLIC_SUPABASE_ANON_KEY`, `EXPO_PUBLIC_SUPABASE_ANON_KEY` |
| The key a browser may hold, the publishable key first | `SUPABASE_PUBLISHABLE_KEY`, `NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY`, `NEXT_PUBLIC_SUPABASE_PUBLISHABLE_DEFAULT_KEY` |
| The key that bypasses row level security, the legacy service role key first | `SUPABASE_SERVICE_ROLE_KEY`, `SUPABASE_SERVICE_KEY` |
| The key that bypasses row level security, the secret key first | `SUPABASE_SECRET_KEY` |
| The branch's pooled connection string, as a service reaches it | `POSTGRES_URL`, `POSTGRES_PRISMA_URL` |
| The branch's direct connection string, as a service reaches it | `POSTGRES_URL_NON_POOLING`, `SUPABASE_DB_URL`, `DIRECT_URL` |

Each value **replaces** one of the same name from the manifest or from your
secrets. Everywhere else a variable a service already has is kept, because
somebody chose it. Here the value it already has is production's, and keeping
it is the fault. A service does not have to declare a name to be given it.

Supabase has two generations of keys and a project may have either or both.
Each row above takes the kind it is named for and falls back to the other, so
an application written against `SUPABASE_ANON_KEY` works on a project that has
only a publishable key. A name the branch has no key for at all is **removed**
from the service, and `af up` says which. An application that reads it finds
it missing, which is an error you can read; left alone it would hold
production's key.

Five names are always removed, because an environment has no value to give
them: `POSTGRES_HOST`, `POSTGRES_USER`, `POSTGRES_PASSWORD` and
`POSTGRES_DATABASE`, which are no use without the port a contained service
connects on, and `SUPABASE_JWT_SECRET`, which the Management API does not hand
out for a branch. Read the whole connection string from one of the names above
instead.

The connection string names matter more than they look. Production's pooler
and a branch's pooler are the same host, and the project is chosen by the user
name inside the connection, so no host rule can tell them apart. An
application that read production's `POSTGRES_URL` would have connected to
production's database.

If the keys cannot be read, `af up` fails and nothing starts. The token needs
permission to read the branch project's API keys, including the secret ones.
There is no fallback to your secrets, because that fallback is the fault.

A required variable still has to resolve before any of this happens. A service
that declares `NEXT_PUBLIC_SUPABASE_URL` without `required: false` needs some
value for it in your secrets, which is then replaced.

The previous release that a [rolling deploy check](/docs/concepts/insights)
starts and the container a migration rehearsal runs your migration tool in are
each on a branch of their own, and are given that branch's values the same way.

### The page your browser loads

Next.js, Vite, SvelteKit and Expo compile the variables a browser may read into
the page bundle while the image is built. Setting one on the container
afterwards changes what the server reads and not what the browser was sent.

So for a service that reads one of the public names above, the build receives
the branch's value as a build argument. A service reads a name when it declares
it under `env`, or when a `.env` or `.env.production` file in its directory
sets it, or the variant of either that a framework reads on one machine only.
Only the address and the browser's key are ever build arguments. The key that
bypasses row level security never is.

A build Antifailure generates for a Node service declares the argument for you.
A Dockerfile of your own receives the ones it declares, and `af up` names any
it does not. Add both lines before the build step:

```dockerfile
ARG NEXT_PUBLIC_SUPABASE_URL
ENV NEXT_PUBLIC_SUPABASE_URL=$NEXT_PUBLIC_SUPABASE_URL
```

Such a service gets one image per environment rather than one shared by all of
them, and its first build in each environment is a full build. That is correct
rather than a cost to work around: the bundle carries the branch's address, so
the image differs. A service that reads none of these names keeps one image.

### What it may reach

`<ref>.supabase.co` is one customer's project and `*.supabase.co` is all of
them, production's included. A rule cannot say "only this environment's
project", because that project does not exist until the environment does. So
this is not a rule. The provider tells the egress sidecar which hosts are the
branch's own, and the sidecar applies that after the rules:

- The branch's own hosts are allowed, with no rule and with no `egress`
  section at all: `<ref>.supabase.co`, `db.<ref>.supabase.co`,
  `<ref>.storage.supabase.co` and `<ref>.functions.supabase.co`.
- Every other host under `supabase.co` or `supabase.in` is refused, whatever
  the manifest says. `*.supabase.co` in `allow` does not open one. Neither does
  a wider pattern.
- Every host under `supabase.com` is refused too. That is where the pooler
  hosts and the Management API live, and each is shared by every project,
  production's included, so none of them is ever the branch's own. An
  environment reaches its own database through the address it was given, which
  does not go through these rules.
- A rule naming a host exactly is honoured. A wildcard reaches a project by
  reaching every project; an exact host is you choosing that one.
- A tunnel opened for one of these hosts has to name the same host in its TLS
  handshake. Supabase serves every project from the same addresses and picks
  the project from that name, so a tunnel for the branch that asks for
  production inside is closed.

`af net explain`, `af net policy`, the MCP egress tool and the change analysis
answer from the manifest, where the branch does not exist yet. They refuse
every Supabase project host that no rule names exactly and say why, and they
name the host of `database.project` as production:

```
GET https://abcdefghijklmnopqrst.supabase.co/rest/v1/profiles

  BLOCK

  abcdefghijklmnopqrst.supabase.co is the Supabase project this environment was
  branched from, which is production and not this environment's own, so it is
  refused. The rule for *.supabase.co would have decided allow, and a rule that
  covers every Supabase project does not open one of them. Write a rule naming
  abcdefghijklmnopqrst.supabase.co exactly if the environment is really meant to
  reach it.
```

`af init` writes no rule for Supabase when the database is Supabase, and fills
in `project` from `supabase/.temp/project-ref` or from a `project_id` in
`supabase/config.toml` that is a project reference. A manifest written before
this that carries `*.supabase.co` keeps working and is confined in the same
way. You can delete the rule.

What this does not cover. A request addressed to an IP address has no name to
read, so the ordinary rules decide it, and with no rule for that address it is
refused. A connection the sidecar does not read inside is held to the name in
its handshake and not to the `Host` header encrypted behind it, so an
application that deliberately sent a different one would not be noticed here.
A page in your own browser talks to whatever address its bundle was built
with, without passing the sidecar, which is what the build argument above is
for.

## What it costs

A branch is a running project and is billed by the hour, at Micro compute
roughly $0.0134 an hour, about $10 a month if you leave one up. Compute credits
do not apply to branch compute. Branches are also outside the spend cap.

The practical consequence is that `af down` is not tidiness, it is the bill. So
is the leak detector, and so is the sweep described below.

## What it creates

| Name | What it is |
| --- | --- |
| `af-cand-<version>` | A golden being built. It exists for the minute between creating the branch and publishing it. |
| `af-gv-<version>` | A published golden: masked, scanned, and branchable. |
| `af-env-<environment>` | One environment's database. |

Publishing is the rename from `af-cand-` to `af-gv-`, and it happens only after
verification returns without an error. Nothing else marks a golden as
publishable, so a refresh that dies at any point leaves a candidate that nothing
will branch, and a candidate more than two hours old is swept on the next
refresh.

Everything else in the project is left alone, including branches somebody made
by hand. One of those deserves naming: **the first branch request a project
ever receives registers a row for production itself**, with `is_default` set
and a `project_ref` equal to the project's own. It appears in every branch
listing from then on.

That row is not always called `main`. On a project that had never had a
branch, Supabase answered the first create with that default row, carrying the
name that was asked for, such as `af-cand-<version>`, and created no preview
branch at all. A row that is the default branch, or whose `project_ref` is the
configured project, is production, whatever it is called. The provider never
uses one as a candidate, a golden or an environment, never connects to it, and
never renames, fills, masks, sweeps or deletes it. Two errors say so:

- `AF-DB-047`: a create was answered with the default branch. Nothing was
  connected to, written or deleted. Run the command again. The provider does
  not send a second create by itself, because Supabase's published Management
  API description does not say that the next request makes the preview branch,
  and a guess is not something to make against a production project.
- `AF-DB-048`: something asked the provider to read, rename or delete a branch
  that turned out to be the default one, for example an environment record
  written before this check existed. The request is refused before anything
  is sent.

After `AF-DB-047` the default branch keeps the name the create asked for. That
is harmless, and you can rename it back to `main` on the Branches page of the
Supabase dashboard.

Branches are created persistent. An ephemeral Supabase branch is paused after
inactivity and deleted when its pull request closes, and an environment has
neither a pull request nor a tolerance for its database quietly stopping.

The provider reads the branch, clears persistence, then deletes, in that order.
If Supabase still refuses with the persistence message (a race, or the branch
was made persistent again), it clears persistence once more and tries once more.
No loop. A delete answering 404 is success.

This is the supported way to remove every golden, so nobody has to PATCH by hand:
`af golden gc --all --yes`.

## What a branch is filled with

A copy between two Supabase databases is not a plain `pg_dump` into
`pg_restore`, and the reasons are worth knowing before you debug one.

The platform owns `auth`, `storage`, `realtime`, `graphql`, `extensions`,
`vault` and others in the source **and** in the target, so a whole database copy
fails immediately on `schema "auth" already exists`. Those schemas are excluded.
So are the publication and the six event triggers Supabase creates, which exist
in both databases and are owned by a role you are not.

What travels is your own schemas, plus the rows of two tables the platform owns:

- `auth.users`, because the commonest shape in a Supabase application is a table
  with a foreign key to it. Without those rows the restore reaches the foreign
  key, fails to validate it, and carries on: the data lands and the constraint
  does not. A golden published from that has referential integrity that silently
  is not there.
- `auth.identities`, because a user without one cannot sign in, which makes a
  persona a row rather than an account.

Nothing else from `auth` travels. `auth.sessions` and `auth.refresh_tokens` in
particular do not, and that is deliberate: a session token is not personal data
by any rule the verification scanner applies, so masking would not touch it, and
a golden carrying live sessions would hand anybody who can reach a branch a
working login as a real customer.

Because `auth.users` rows do travel into the golden, **your masking rules have
to cover them**. If they do not, verification finds the addresses and the
refresh fails with `AF-MSK-002` naming the column. That is the intended
outcome; a golden is not published either way.

The list of platform schemas is not hardcoded alone. It is a known set combined
with whatever the source database says is owned by one of Supabase's own roles,
so a schema Supabase adds after this was written is excluded without waiting for
a release. Your own schemas belong to `postgres` and are never caught by it.

### Migrations, the golden and the environment

A golden carries the schema, so a branch of it is migrated already. A service's
`migrate` command only matters for a migration newer than the golden, and
`af golden refresh` brings those in by building a new golden. The command runs
inside the service's own image, which holds neither the Supabase CLI nor `psql`
unless you put them there, so `af init` writes no `supabase db push` for a
generated image and says so in a comment above `services:`. Your SQL files under
`supabase/migrations` are still read by the
[migration rehearsal](/docs/concepts/insights), which replays them from the host
and needs no `migrate` command at all. If you want the environment to apply
newer migrations itself, add a Dockerfile that installs the CLI and put
`migrate: supabase db push --db-url "$DATABASE_URL"` back; `af up` checks the
program is there before it builds.

### Why the branch is emptied first

Before a golden is restored, the provider drops the application's objects in the
target and leaves the schemas themselves in place. It does that on every
restore, not only on a reset, because a branch is not reliably empty when it is
created: a project with migration history gives its branches the migrated schema,
and restoring a golden's version of the same tables on top of that fails.

It does not run `DROP SCHEMA public CASCADE`, and neither should you. Supabase's
grants to `anon`, `authenticated` and `service_role` are partly default
privileges keyed to that schema, so dropping it takes them with it and every
table you create afterwards is invisible to the REST API, with nothing in any
log to say why.

### Why a new branch is left alone first

Supabase reports a new branch healthy before it has finished with it. It replays
the project's recorded migrations into the branch in the background and restarts
the branch's Postgres once more, so a restore that starts at the first sign of
health is killed with "terminating connection due to administrator command", or
finds objects the replay created after the branch was emptied.

Before a restore the provider waits for the branch's own workflow to report that its
migrations passed or failed, since both mean Supabase has stopped writing. A branch
that reports only that its functions were deployed is not believed until it has said
so for 45 seconds, because a real run showed that status ten seconds before the
migration replay finished. Then it waits for the
database to answer, and for three checks five seconds apart that report the same
server start time. Then it empties the branch, asks again whether anything was
recreated, and empties it again, up to three times. If the server still restarts
under a restore, or the restore stops because an object already exists, the restore
starts over, up to four attempts with a growing pause. That is safe because a restore begins by emptying the branch. A data error
such as a unique or check violation is never repeated. The error names the stage,
the attempts and the SQL state code, and shows the first line `pg_restore` printed and
never a row.

## Reset

`Reset` is this provider's own rather than Supabase's. The platform's branch
reset returns a branch to its migration history, which is not the golden's state
and would discard the data the environment was given. Reset here empties the
branch and restores the golden, which is the same path a first branch takes,
sequences included.

Each branch records who made it (hashes only, never a path or host name), and a
reset or a delete is refused with `AF-DB-051` when another running checkout, run
or machine owns it. After a teardown that leaves a database alone, nothing removes that branch at its expiry by itself; a later run on the same environment, or a manual delete, does, and the provider bills it until then.

## Direct and pooled connections

Both are real and they differ. Migrations and restores get the direct string on
port 5432; services get the transaction pooler on 6543, whose user is
`postgres.<branch-ref>`.

A branch's direct host, `db.<ref>.supabase.co`, can publish only an IPv6
address. On a machine with no IPv6 route that host cannot be reached at all, so
when the direct host has no IPv4 address and this machine has no IPv6 route,
the "direct" string uses the pooler host in session mode instead: port 5432,
user `postgres.<branch-ref>`, which Supabase serves over IPv4 and which runs the
same DDL and restores a transaction pooler cannot. Anything that makes that
choice uncertain, a failed lookup or no primary pooler entry, keeps the direct
string, so this is never worse than before.

Supabase's pooler endpoint returns a connection string with the literal text
`[YOUR-PASSWORD]` where the password belongs. This provider assembles the string
from the pooler's fields and the branch's own password rather than handing that
one through, and it refuses to hand out a read replica as the pool.

## Personas

Supabase owns `auth.users` through GoTrue, and a user written directly as a row
is not an account that can sign in. A golden carries the rows so that foreign
keys resolve; creating a persona that can actually log in is the job of the
Supabase auth adapter, described in [Personas](/docs/guides/personas).

## The branch's auth

A branch is a project of its own, and its auth starts with the parent project's
settings. That has three consequences for an environment, and Antifailure
handles each on the environment's own branch only.

**Where links lead.** The branch inherits production's site URL, so a sign in
link its auth builds points at production. At `af up`, once the environment's
address is known, the provider sets the branch's `site_url` and
`uri_allow_list` to that address through `PATCH /v1/projects/{ref}/config/auth`
and reads the setting back. The call is refused for the production project, for
the default branch, and for any branch that is not an environment's (a golden
keeps the config it has), the same way a rename or a delete is. If the branch
does not keep the setting, `af up` finishes and lists it as degraded. When the
engine makes a sign in code it also passes the environment's address as
`redirect_to`, and it withholds any link that leads elsewhere.

**Who the persona is.** `auth.users.role` is the Postgres role in the token, so
it is always `authenticated`. The persona's own `role:` is written to
`user_metadata.role`.

**Whether mail can be sent.** It cannot, on purpose. The branch inherits the
parent project's custom SMTP block, host and credentials included, and a branch
that could use it could send real mail through production's provider. So `af up`
overwrites the branch's SMTP host and port with a sink that accepts nothing and
clears its SMTP user and password without reading them. This happens right after
the branch is created and before any service starts, and it does not depend on
the site address. The settings are
read back, and if the clear cannot be confirmed `af up` stops and removes the
environment (AF-DB-050), so no service runs with production's mail provider
still attached.
The branch's mailer answers `500 Error sending magic link email`, so an
application that asks for a code itself never shows its code field. `generate_link`
and `/auth/v1/verify` do not send mail; that they are unaffected still needs a
run on a real branch. See [Personas](/docs/guides/personas) for the two ways
through, `login: session` and a branch with SMTP of your own. The Management API
accepts `smtp_host`, `smtp_port`, `smtp_user`, `smtp_pass`, `smtp_admin_email`
and `smtp_max_frequency` on that same endpoint, and Supabase documents branch
secrets for SMTP credentials. Antifailure does not configure a mail server for
the branch itself, because the server would have to be reachable from Supabase's
network and nothing the engine runs is, and whether the endpoint accepts SMTP
settings for a branch project has not been measured.

## The status MIGRATIONS_FAILED on a branch

The Management API lists an environment's branch, and the golden's, as
`MIGRATIONS_FAILED` while `af` reports success. That is expected: Supabase
replays the project's migrations on a new branch and the replay fails, and the
branch is then emptied and filled from the golden, which is what the environment
uses. Nothing there needs chasing.

## Where the attestation lives

Inside the golden, in a table, so it travels with the data it describes:

```sql
SELECT version, rules_hash, created_at, attestation
FROM _antifailure.golden;
```

A branch restored from a golden carries the row, so anybody holding an
environment can read what was scanned and what was found without asking the
engine or the Supabase API.

## The API acknowledges writes before it can read them back

Two windows, both found by running the conformance suite repeatedly rather than
once, and both worth knowing if you automate against this API yourself.

Creating a branch answers 201 with an identifier, and asking for that identifier
can answer 404 for the next few seconds. Reading that as "the branch does not
exist" fails a refresh four seconds in.

Renaming a branch answers 200 with the new name while the branch LISTING still
carries the old one. Publishing a golden is a rename, so a caller that branched
in that window was told its golden had no valid verification attestation. The
golden was verified. The listing had not caught up, and the operator would have
been sent to look at their masking rules.

This provider waits out both, for a minute each, and treats exceeding that as a
real failure rather than waiting longer.

## When a run is killed

A killed run can leave branches behind, and branches cost money, so there is a
sweep:

```
AF_SUPABASE_SWEEP=1 \
AF_SUPABASE_TOKEN=... \
AF_SUPABASE_PROJECT_REF=... \
go test ./internal/db/supabase -run TestSweepLeftovers -v
```

It removes only branches carrying this provider's prefixes, never the default
branch, and it proves the project is clean afterwards rather than reporting
success and leaving you to check the invoice.

## What was proven, and how

Every behaviour in the shared conformance suite passes against the real
Supabase Management API, on a project created for the purpose. Not against a
fake: a fake would have agreed that a persistent branch can be deleted, that a
database copies cleanly into another one, and that the pooled connection string
you are given can be connected to. None of those is true.

[What the application is given](#what-the-application-is-given) is the
exception, and it is stated here rather than left to be assumed. The shape of
the API keys listing was read from Supabase's published OpenAPI description
and from a real project's listing, and the tests answer in that shape and
refuse what the real endpoint refuses. No environment has yet been brought up
on a real branch with it, so that a branch project's keys can be revealed with
an ordinary access token, and that every host a branch serves is on the list
above, are read from the description and not measured.
