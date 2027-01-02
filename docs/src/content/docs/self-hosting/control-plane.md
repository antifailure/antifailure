---
title: The control plane
description: What it adds, why everything works without it, and how to run one.
sidebar:
  order: 1
---

Antifailure works without a control plane. `af up` builds an environment on the
machine it runs on, and nothing calls home.

The control plane is what a team adds when one person's laptop stops being the
right place for the answer: environments that outlive a CI job, a reviewer who
wants to open one, scheduling across a queue, quotas, and history.

## Everything degrades to local

```
AF-CP-001 The Antifailure control plane at https://cp.example.com could not
be reached.
  Next: To work without it, run 'af logout' or unset AF_CONTROL_PLANE_URL.
  Antifailure still runs locally.
```

```
AF-CPL-003 The Antifailure control plane could not be reached: dial tcp: i/o
timeout
  Next: Check AF_CONTROL_PLANE_URL and your network. App copies keep working.
  Events are held and sent when the control plane returns.
```

Environments keep running and teardown still works, because teardown reads the
local journal rather than the control plane.

## Running one

### Which tag to run

`main-fa6c8aa` is a published image, and the tag names the commit it was built
from. Each published image is tagged `main-<short sha>`, so a newer one is
usually available; list what exists with

```sh
curl -s "https://ghcr.io/token?scope=repository:antifailure/control-plane:pull&service=ghcr.io" \
  | sed -n 's/.*"token":"\([^"]*\)".*/\1/p' \
  | xargs -I{} curl -s -H "Authorization: Bearer {}" \
    https://ghcr.io/v2/antifailure/control-plane/tags/list
```

Each promoted build also tags the control plane images `latest` and
`build-<id>`, pointing at the same image that was built for that commit.
`latest` follows the newest promoted build, so it moves. Pin a `main-<sha>` or
`build-<id>` tag in production, not `:latest` or a version tag. A sha tag names
the commit it was built from, which is what lets `tools/claimcheck` fail the build
if the pinned image cannot run the steps below. `:latest` moves, and the
`:v0.1.1` image was published from a different commit than the `v0.1.1` git tag,
so neither names anything checkable.


### Before you start

This example runs on one machine with Docker, OpenSSL, curl and port 8080
free. Keep the same shell open. It creates a **disposable** Postgres database
on a Docker network where the server can reach it as `db`. Only the server
publishes a port, and only on this machine. For a permanent installation,
use a persistent database, keep its credentials in a secret store and serve
the public address over HTTPS.

You also need a GitHub sign-in client. Export `AF_GITHUB_CLIENT_ID` and
`AF_GITHUB_CLIENT_SECRET` in your shell and register this callback:
`http://127.0.0.1:8080/auth/github/callback`. This is for signing in, not
installing the GitHub App on a repository. Without a working provider or
a local simulation of it, you can start the server but cannot finish step 4.

```sh
server=http://127.0.0.1:8080
owner_password=$(openssl rand -hex 24)
owner_url="postgres://owner:$owner_password@db:5432/antifailure"
app_url="postgres://af_app:$(openssl rand -hex 24)@db:5432/antifailure"

docker network create af-local
docker run -d --rm --name af-db --network af-local --network-alias db \
  -e POSTGRES_USER=owner -e POSTGRES_PASSWORD="$owner_password" \
  -e POSTGRES_DB=antifailure postgres:17-alpine
docker exec af-db pg_isready -h 127.0.0.1 -U owner -d antifailure
```

Repeat the last command until it says **accepting connections**. If it
doesn't, check `docker logs af-db`. Stop if any of the next steps fails.

### Start the server and create the first owner

```sh
# 1. Apply the schema and create the application role.
docker run --rm --network af-local \
  -e AF_MIGRATION_DATABASE_URL="$owner_url" -e AF_DATABASE_URL="$app_url" \
  ghcr.io/antifailure/control-plane:main-fa6c8aa node bootstrap.mjs

# 2. Serve without the migration credential or AF_MIGRATE.
docker run -d --name af-server --network af-local \
  -e AF_DATABASE_URL="$app_url" -e AF_APP_BASE_URL="$server" \
  -e AF_GITHUB_CLIENT_ID -e AF_GITHUB_CLIENT_SECRET \
  -e AF_GITHUB_REDIRECT_URI="$server/auth/github/callback" \
  -p 127.0.0.1:8080:8080 ghcr.io/antifailure/control-plane:main-fa6c8aa

curl -fsS "$server/readyz"
```

Docker returns before the server is ready. The first request can return
an empty reply or a connection reset. Repeat the curl command until it
returns `"ready":true` before creating the organization or signing in.
If it keeps failing, check `docker logs af-server` and the database address.
Unlike `/health`, `/readyz` checks the database connection.

```sh
# 3. Create the organization. It has no members yet.
docker exec af-server node apps/api/src/backup-cli.ts create-org \
  --url "$owner_url" --org acme --name "Acme" --github-login acme
```

**4. Open http://127.0.0.1:8080 and sign in once** to create your account.
Replace `you` below with the GitHub login you just used. This grants that
account ownership and records the change in the audit log.

```sh
docker exec af-server node apps/api/src/backup-cli.ts break-glass \
  --url "$owner_url" --org acme --github-login you --role owner --reason "first owner"
```

If the browser says GitHub refused sign-in even though the account exists,
check `AF_APP_BASE_URL`. The server needs it to send the browser back after
sign-in. Use the same origin for the GitHub callback as in step 2.

After step 4, sign in again to enter the organization as its owner. Then
[connect the engine](#connecting-an-engine) to record your first result.

On a host without Docker, the equivalent command is
`af-control-plane-backup`, as shown in the [operations
page](/docs/self-hosting/operations#nobody-can-sign-in).

Step 3 prints what it did:

```
organization  acme (its new uuid)
name          Acme
github        acme
audit entry   1

The organization exists and has no members, which grants nobody anything.
Sign in through GitHub so your account exists, then:

  af-control-plane-backup break-glass --url <admin> --org acme \
    --github-login <your login> --role owner --reason "first owner"
```

Steps 3 and 4 take the connection string step 1 used, not the one step 2 serves
with. The application role is subject to the row level policies and can neither
create an organization nor read across tenants, which is the point of it.

Step 3 is only for the case where no GitHub App is installed yet. Naming
`--github-login` the account you will later install the App on makes that
installation adopt this organization instead of creating a second one beside it,
because the App derives an organization's slug from the account's login.

`--dry-run` on either reports what would change and writes nothing. Both are
idempotent: running `create-org` again reports the organization that is already
there and leaves its name and GitHub login exactly as they are, in case an
installation has adopted it since.

Every variable it reads is in the [configuration
reference](/docs/reference/control-plane), including retention and the schema
maintenance that keeps the events table partitioned.

On Kubernetes, use the chart in `deploy/helm/antifailure-control-plane`, which
runs step 1 as a Job before the Deployment rolls. It installs on any conformant
cluster and is developed against kind.

The Job runs step 1 only, so run step 3 once by hand against the pod:

```sh
kubectl exec "$(kubectl get deploy -l app.kubernetes.io/name=antifailure-control-plane -o name)" \
  -- node apps/api/src/backup-cli.ts create-org \
  --url postgres://owner:...@db:5432/antifailure \
  --org acme --name "Acme" --github-login acme
```

Its `values.yaml` names every setting on the reference page that an installation
is meant to choose, with the argument for each one written where you set it.
`tools/wirecheck` compares the reference page against both supported installation
routes, the Terraform module and this chart, and fails the build when either
cannot deliver a variable and no row in `tools/docs/wiring-exemptions.tsv` gives
a reason. Eight variables have such a row for the chart.

That check was added because the chart could not set 23 of them, including
`AF_SITE_ORIGIN`, and nothing said so. A missing setting does not present as a
missing setting: the operator portal answers as though the installation has no
customers, the enterprise contact form on a marketing site tells the visitor to
check their network connection, and analytics records nothing. `helm install`
prints which of these are off in the release it just created.

`extraEnv` puts anything the chart does not name into the serving container. It
is the escape hatch for a variable added faster than this chart learns it, and
it is deliberately not counted as delivery by the check above, so a new setting
still earns a named value.

## Two database roles, on purpose

The application connects as an unprivileged role that cannot run DDL. A role
that can `ALTER TABLE` can drop the policies that isolate tenants, so the role
serving requests is deliberately not that role.

### `antifailure_app` is not an account

Migration `0001_init.sql` creates `antifailure_app` as `NOLOGIN`. It is a GROUP
role that holds the grants. **Nobody can connect as it.** The application
connects as a *separate* login role that is a member of it and owns nothing:

```sql
-- Run by the bootstrap step above. Shown here for anyone doing it by hand.
CREATE ROLE af_app LOGIN PASSWORD '...' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
GRANT antifailure_app TO af_app;        -- after the migrations, not before
GRANT CONNECT ON DATABASE antifailure TO af_app;
```

The grant has to come *after* the migrations, because that is what creates
`antifailure_app`.

If you skip it, the schema migrates, the server starts, `/health` returns 200,
and every query fails with:

```
ERROR:  relation "organizations" does not exist
```

A role with no `USAGE` on the schema is told the relation is not there rather
than that it lacks permission. Check the membership directly:

```sh
psql -c "SELECT pg_has_role('af_app', 'antifailure_app', 'MEMBER')"   # expects t
```

### What the unprivileged role cannot do

Verified against a real Postgres rather than asserted:

| Attempt | Result |
| --- | --- |
| `ALTER TABLE users DISABLE ROW LEVEL SECURITY` | refused, `must be owner of table users` |
| `DROP POLICY self_or_shared_org ON users` | refused, `must be owner of relation users` |
| `CREATE TABLE ...` | refused, `permission denied for schema public` |
| `UPDATE` or `DELETE` on `audit_entries` | refused, `permission denied` |
| `ALTER ROLE af_app BYPASSRLS` | refused, needs `CREATEROLE` |
| `SELECT` with no tenant set | returns nothing, rather than everything |

Tenant isolation is row level security in Postgres rather than a `WHERE` clause
in the application. The suite runs every query as a second tenant and asserts it
sees none of the first's rows, on every table, and fails if a new table appears
that nobody classified.

## Connecting an engine

An engine token is what a self-hosted engine presents. It belongs to the
organization rather than to whoever made it, so it keeps working after they
leave, and it carries no identity: it can send events and read an environment
back, and it cannot reach a key, a member, or another token.

**A job in GitHub Actions needs none of this.** Give the workflow
`permissions: id-token: write` and point it at this control plane, which the
pull request the App opens does for you and the `AF_CONTROL_PLANE` repository
variable does for a file copied by hand, and the engine trades the identity GitHub signs for that job for a short-lived
credential of its own, at `POST /v1/engine/token`. Nothing is stored in the
repository and nothing has to be rotated. The rest of this section is for an
engine running somewhere GitHub will not vouch for it: a developer's machine, a
self-hosted runner outside Actions, or another CI system.

### Record the first result

On your machine, set the address **before** signing in. Use the public
address you set as `AF_APP_BASE_URL` on the server. Approve the code in your
browser. The login saves a credential for that address, but it does not
select the address for later commands. Omit `--scope tokens.manage` if you
only want to run tests here and won't create a token for another runner.

```sh
export AF_CONTROL_PLANE_URL=http://127.0.0.1:8080
af login --control-plane "$AF_CONTROL_PLANE_URL" --scope tokens.manage
```

Keep the address set in every shell that runs tests. Without it, a saved
self-hosted login alone leaves the result on your machine without warning.
If you set `AF_CONTROL_PLANE_TOKEN` but omit the address, the engine tries
the hosted service instead. Set the address and token together.

In a [project with a runner](/docs/getting-started/quickstart) and at least
one workflow, check that the Git remote `origin` identifies the repository.
If the checkout has no remote, supply the owner and repository name yourself.
Without that information the server can store events without showing a run.

```sh
# Only if origin is missing. Replace acme/orders with your repository.
export GITHUB_REPOSITORY=acme/orders
```

Run this in the same shell. Your saved login is enough for this test.

```sh
af ci --report-json report.json
```

In the console, open **Runs** and refresh the page. Under **Recent runs**,
open **workflows** for your repository and branch, not a comparison run.
Compare **Verdicts**, or **Results** in newer versions, with the workflow name and verdict in `report.json`.
**Complete** means the run finished, not that the check passed. A local
report alone does not show that the server recorded the result.

### Give a separate runner an engine token

The local example only accepts connections from this machine. For a
runner on another machine, use an HTTPS address it can reach instead of
`127.0.0.1`. Sign in to that server with `--scope tokens.manage` and
create the token in the same shell:

```sh
af token create ci --control-plane "$AF_CONTROL_PLANE_URL"
```

The scope has to be asked for by name because minting produces a credential, and
the words appear on the screen where the login is approved. A token from a plain
`af login` cannot mint one, so a terminal credential is not a credential factory,
and neither is an engine token: only a person who is an owner or an admin right
now can mint.

`af token create` prints the token once. Set both variables on the runner.
Store the token as a CI secret, not in the repository. For example:

```sh
export AF_CONTROL_PLANE_URL=https://cp.example.com
export AF_CONTROL_PLANE_TOKEN=aft_...
```

Only the hash is stored, so nothing can show it again. Losing it means minting
another and revoking the old one with `af token rm <prefix>`, which takes effect
on the next request rather than at the end of a cache window. `af token list`
shows every token with when each was last used, revoked ones included, because
the question it is usually asked is whether the token that stopped working is
the one you revoked.

```
AF-CPL-001 No token for the Antifailure control plane is set.
  Next: Run 'af login' then 'af token create ci', and set
  AF_CONTROL_PLANE_TOKEN to what it prints. Everything except this command
  works without one.
```

```
AF-CP-002 The Antifailure control plane rejected this machine's token.
  Next: Run 'af token create ci' and set AF_CONTROL_PLANE_TOKEN to what it
  prints. The old token was revoked, has expired, or belongs to a different
  control plane.
```

## Reading an environment

```
AF-CPL-002 The Antifailure control plane has no app copy called
env-pr-41.
  Next: Check the name with 'af env list'. If it is right, check that the
  machine that created it was sending events to this control plane.
```

The second half is usually the answer: an engine with no token, or one pointed
at a different control plane, creates environments the control plane never hears
about.

## Remove the local example

When you finish with the disposable example, these commands **delete its
database and results**:

```sh
docker rm -f af-server af-db
docker network rm af-local
unset owner_password owner_url app_url server AF_CONTROL_PLANE_URL
```

## Health checks

`/health` returns `{"ok":true}` and **does not touch the database**. It answers
"is this process running", which makes it a correct liveness probe and a wrong
readiness probe: a replica that has lost its database still returns 200 and
would still be sent traffic.

So the Helm chart and the Terraform both use `/health` for liveness only, and a
TCP check for readiness. If you write your own probes, do the same.

## The audit log

Append only, enforced by the grants rather than by the code: the application
role has `INSERT` and `SELECT` on it and nothing else, and `UPDATE`, `DELETE`
and `TRUNCATE` are explicitly revoked. Entries are hash chained, so removing one
from the middle leaves a break that anybody can detect.

Related: [configuration](/docs/reference/control-plane), [GitHub](/docs/guides/github).
