---
title: Masked copies
description: How Antifailure copies your production database, removes personal data, and gives each test its own branch.
sidebar:
  order: 1
---

A masked copy is a copy of your production database with personal data replaced.
Antifailure calls it a **golden**, and the `af golden` commands manage it. Each
environment, which is a temporary copy of your app, gets its own branch of that
copy. Your tests then run on data shaped like production and never touch the
production database.

```
production ──copy──> candidate ──mask──> ──scan──> masked copy
                                                       │
                              ┌────────────────────────┼────────────────┐
                              ▼                        ▼                ▼
                          env for PR 41           env for PR 42    env for PR 43
```

If the scan finds personal data, the copy is thrown away.

## Commands

```sh
af golden list          # what exists, newest first
af golden refresh       # build a new version from the source
af golden verify <ver>  # scan an existing one again
af golden gc            # list versions past the retention count; nothing is removed
af golden gc --yes      # remove exactly what that listed
af golden pull [ver]    # bring a published one onto this machine
```

## Settings

```yaml
database:
  source_url_env: PRODUCTION_DATABASE_URL
  golden:
    schedule: "0 6 * * *"
    max_age: 24h
    retain: 5
```

| Setting | Default | What it does |
| --- | --- | --- |
| `source_url_env` | none | The name of the variable that holds a read only connection string for production. |
| `seed` | none | A command that creates and fills the tables, for a project that does not copy production. Set this or `source_url_env`, not both. |
| `golden.schedule` | none | When a refresh is due, as a five field cron expression. |
| `golden.max_age` | `168h` | How old the newest copy may be before it is refreshed. |
| `golden.retain` | `5` | How many versions `af golden gc` keeps, from 1 to 100. |
| `golden.storage` | `local` | Where copies are published: `local`, `azure_blob`, `s3` or `gcs`. |
| `golden.storage_url` | none | The variable that holds the store's URL. |

The connection string is read on the machine that runs the refresh, and is never
stored.

With neither a source nor a `seed`, a refresh makes an empty copy. Your migrations
then create the schema.

## No production access?

You can still test with rows, in one of two ways.

**A teammate can read production.** They publish the masked copy, and you fetch it
with `af golden pull`. See
[Share one copy with your team and CI](#share-one-copy-with-your-team-and-ci).
Both machines need the same `antifailure.yaml` and `masking.yaml`. The first says where
the copy is stored, in `golden.storage` and `golden.storage_url`. It also names the
production variable in `source_url_env`, and on your machine that one can stay without
a value. `af up` and `af setup` use the copy that is there. A CI runner starts without
one, so run `af golden pull` there before the check.

**Nobody can, or there is no production yet.** Set `database.seed` to a command that
makes test data. `af setup` asks for one when you answer no to copying your real
database.

```yaml
database:
  seed: npm run migrate && npm run seed
```

Antifailure runs the command in your repository, on the machine that makes the copy,
with `DATABASE_URL` set to a new, empty database. That is before the environment runs
your migrations, so the command has to create the tables too. Here `npm run migrate`
creates them, and `npm run seed` stands for your own script that adds rows. Install
what the command needs first, also in CI. The rows are masked and scanned like
production's, so use made-up addresses such as `ada@example.com`. Keep passwords and
keys out of the command, because `antifailure.yaml` is committed. `af setup` refuses
to save one that it recognises.

The copy is used again until the text of the command changes. After you change a
script that it runs, run `af golden refresh`.

It has a cost. When the command runs your migrations, a copy made from your change
already has the new migration, and there is nothing left to test. So `af ci` does
not measure how long that migration takes on old rows or what it locks. It can still
look for lost records, on a second database that the version before your change filled.
A runner in CI often has no copy yet, so it makes one from your change every time. To
keep the full check, restore a dump that you saved before the migration, with its
migration history table:

```yaml
database:
  seed: pg_restore --no-owner -d "$DATABASE_URL" testdata/app.dump
```

Test data also has the size and shape that you gave it, not production's.

## When a refresh happens

You can run `af golden refresh` at any time. Antifailure also refreshes before it
starts an environment, in two cases:

- The newest copy is older than `max_age`.
- The `schedule` came due since the last refresh.

With the Docker provider, a newer copy that another project made on the same machine
counts too. It can delay the `max_age` refresh of yours.

No background process runs the schedule. The next command that needs a copy
checks it and tells you why it is refreshing:

```
refreshing the golden first: the schedule 0 3 * * * came due
```

Add a time zone if the hour matters to you:

```yaml
    schedule: "CRON_TZ=Europe/London 0 3 * * *"
```

When clocks go forward and skip the hour you chose, the refresh is due as soon as
the clock passes it. When clocks go back, the repeated hour counts once.

## Versions are immutable

A refresh makes a new version and never changes an old one. An environment keeps
the data it started with. A version is named `gv_<timestamp>_<hash>`, so sorting
by name sorts by age. The hash identifies the masking rules, so two versions made
with the same rules share it.

## Which copy an environment uses

`af up` uses the newest scanned copy that was made for this project. With the
Docker provider, every repository on your machine shares one pool of copies.
Antifailure tells them apart by what made them:

| Recorded | What it is |
| --- | --- |
| `name` | The project name in `antifailure.yaml`. |
| `source_url_env` | The variable that names production, or nothing. The value is not recorded. |
| `seed` | The command that fills a copy when there is no production. |
| masking rules | A digest of `masking.yaml`. |
| `subset` | The part of the database that was copied. |
| `version` | The Postgres major version. |

If you change any of these, older copies no longer match and you need a refresh:

```
AF-DB-012 No safe database copy here was made for this project. 3 were made for
something else.
  Next: Run 'af golden refresh' to make one from the source in
  antifailure.yaml. A safe database copy only matches if the project, source
  database, masking rules, subset and Postgres version are all the same.
```

Each run says which copy it used:

```
branching the database from gv_20260901033741_74234e98, made for acme-billing
from the database named by PRODUCTION_DATABASE_URL, under masking rules a91f0c
```

## Share one copy with your team and CI

One machine can read production and publish the result. Every other machine pulls
it and needs no production access.

```yaml
database:
  golden:
    storage: azure_blob            # or s3, gcs, or local
    storage_url: $AF_GOLDEN_STORE  # the variable holding the URL
```

`storage_url` names a variable because the URL can contain a credential. For `s3`,
the credential comes from `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. See
[golden stores](/docs/providers/stores) for each store.

```sh
af golden pull        # the newest complete version
af golden pull <ver>  # a particular one
```

Each version is two objects. The dump is written first and the signed scan report
second:

```
gv_20260826120000_a1b2c3d4/dump.pgcustom
gv_20260826120000_a1b2c3d4/attestation.json
```

A version without its report is ignored. A pulled copy is scanned again on the
machine that pulled it, and gets a new version name there.

A copy made for another project is refused before it is restored:

```
AF-DB-015 The published safe database copy gv_20260901033741_74234e98 in the local
store at /srv/goldens belongs to a different project.
  Next: Run 'af golden pull <version>' with a version this project published.
  Or run 'af golden refresh' on a machine that can reach the source database.
```

Two limits to know:

- **Protect the store.** The pull does not check who wrote a copy. Anyone who can
  write to the store can publish one, so limit its credentials and bucket policy.
- **A dump larger than 8 GiB is not published.** To make it smaller, copy only
  part of the database. See [subsetting](/docs/concepts/subsetting).

If publishing fails, the refresh still succeeds and this machine can use the copy.
The failure is printed.

## Remove old copies

`af golden gc` lists the versions past `retain`, and `--yes` removes them. Use
`--keep` to change the count for one run. It only looks at this project's copies.
A copy that was never scanned is always listed and does not count toward `retain`.
The same goes for a copy that an earlier version of af made, once there is one that
this version can use. Each database under `datastores` is counted apart, and its
copies are listed with its name in front, such as `events.gv_20260830044013125431_74234e98`.

It always keeps the newest scanned copy. A version that an environment still uses
is refused:

```
AF-DB-005 The safe database copy gv_20260826120000_a1b2c3d4 cannot be deleted,
because 2 app copies still use it.
  Next: Run 'af down' on those app copies first, or keep this version.
```

To remove every copy, including the newest:

```sh
af golden gc --all                            # list them
af golden gc --all --yes                      # remove them
af golden gc --all --yes --with-environments  # also remove databases that use them
```

If an environment still uses a copy, `--all --yes` removes nothing and names the
environments. `--with-environments` deletes their databases first and leaves their
containers, so run `af down` for those. The next `af golden refresh` makes a new
copy.

With the Docker provider each copy is an image, so copies use disk until you
remove them.

## Limits

- **This is not a backup.** The data is masked on purpose. Never restore a masked
  copy into production.
- A version you name may be gone. `AF-DB-004` means it was removed, and
  `af golden list` shows what is left.

Related: [masking](/docs/concepts/masking), [the scan](/docs/concepts/verification),
[subsetting](/docs/concepts/subsetting), [providers](/docs/providers/overview).
