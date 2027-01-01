---
title: Postgres schema changes, and which ones lock your table
description: How long reads and writes wait during common Postgres schema changes on 10 million rows, and the way to do each one that blocks nobody.
change: All schema changes
---
**Some schema changes take a moment. Others stop every query until they are done.** You cannot see that in
the SQL. So we ran each change on 10 million rows while one session kept reading and another kept writing,
and wrote down how long they had to wait.

Each page has the statement, the time on Postgres 15 to 19, the way that blocks nobody, and the error you
get when your data does not fit.

{{list}}

Measured on Postgres 18, with the data in memory. [How we measure](/answers/postgres/how-we-measure) says what
these numbers can and cannot tell you.

## Three rules for all of them

1. **Do not wait for a lock forever.** Start with `SET lock_timeout = '3s';`. Even an instant change waits
   for a long query, and every later query waits behind the change.
2. **One step, one transaction.** Postgres keeps a lock until the transaction ends. Two safe steps in one
   transaction [can block like the slow one](/answers/postgres/add-check-constraint).
3. **Check your own data first.** Duplicates, empty values and orphans stop a migration halfway. A test
   database does not have them.

## When a migration stops

[Postgres error messages](/answers/postgres/errors) lists what Postgres says when a change does not work, with the cause
and a fix that we ran.

## Try it on your own data

These numbers are from our table. Antifailure runs your migration on
[a masked copy of your database](/docs/getting-started/quickstart) for each pull request, and reports the
locks, the rewrites and what broke in your app.
