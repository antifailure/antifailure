---
title: The hosted service
description: What the control plane adds for a team, how to run your own, and how to connect a machine to it.
sidebar:
  order: 3
---

You can use Antifailure without a server. `af up` runs on your machine, and
[`af ci`](/docs/getting-started/pull-requests) runs in your CI.

The control plane is an optional server for teams. It adds:

* A dashboard with the results from every repository.
* Environments that stay up after a CI job ends, which reviewers can open.
* A queue, limits and history.

If it is down, your tests keep working. `af` saves its updates and sends them
when the server is back. You can still delete environments, because the cleanup
log is on your machine.

## Connect your machine

```sh
af login --control-plane https://cp.example.com
```

This opens your browser to sign in and saves the token in your operating
system's credential store. In CI, set `AF_CONTROL_PLANE_URL`. `af logout`
removes the token and cancels it.

## Run your own

You need Postgres and a GitHub OAuth app. There are two steps, and the order
matters.

**1. Prepare the database.** This creates the tables and gives the server's
database user access to them.

```sh
docker run --rm \
  -e AF_MIGRATION_DATABASE_URL=postgres://owner:...@db:5432/antifailure \
  -e AF_DATABASE_URL=postgres://af_app:...@db:5432/antifailure \
  ghcr.io/antifailure/control-plane:main-fa6c8aa node bootstrap.mjs
```

**2. Start the server.**

```sh
docker run \
  -e AF_DATABASE_URL=postgres://af_app:...@db:5432/antifailure \
  -e AF_GITHUB_CLIENT_ID=... \
  -e AF_GITHUB_CLIENT_SECRET=... \
  -e AF_GITHUB_REDIRECT_URI=https://cp.example.com/auth/github/callback \
  -p 8080:8080 ghcr.io/antifailure/control-plane:main-fa6c8aa
```

Use a `main-<sha>` tag so you always know which version is running.
[Which tag to run](/docs/self-hosting/control-plane#which-tag-to-run) shows how
to list them.

On Kubernetes, use the chart in `deploy/helm/antifailure-control-plane`. It runs
both steps for you.

### If every query fails

If you skip step 1, the server starts and `/health` returns 200, but every query
fails:

```
ERROR:  relation "organizations" does not exist
```

Check that the server's database user has access. This must return true:

```sql
SELECT pg_has_role('af_app', 'antifailure_app', 'MEMBER');
```

If it returns false, run step 1.

The [self-hosting guide](/docs/self-hosting/control-plane) covers production
setups.
