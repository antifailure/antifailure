---
title: Migration and query checks
description: Run your migrations on a masked copy of your data, and see which ones lock a table, rewrite it, or slow a query down.
sidebar:
  order: 14
---

A migration that takes four seconds on a test database can lock a production table
for minutes. Antifailure runs your new migrations on a throwaway branch of your
masked production data. It reports which statements are slow, which lock or rewrite
a table, which queries got slower, and whether your current release still works
while you deploy.

```sh
af insights
```

These checks also run in `af ci`, so the results reach your pull request.
`af test` runs them when your change has a migration. All of them are on by
default.

`af ci` also compares how often each query runs with your base branch. You do not have to
save anything for that. See [Slower queries](#slower-queries).

To compare the time and the plans of your queries as well, save a report on your base
branch first:

```
af insights --save baseline.json      # on main
af insights --baseline baseline.json  # on your branch
```

In `af ci` the same flags are `--save-baseline` and `--baseline`. When you pass a file,
`af ci` uses that file and nothing else.

## Settings

```yaml
insights:
  enabled: true
  migration_rehearsal: true
  query_regression: true
  plan_diff: true
  regression_factor: 1.5
  regression_min_ms: 5
  large_table_rows: 100000
  rolling_compatibility:
    when: risky
    against: merge-base
```

These are the defaults. Set one check to `false` to turn off that check only. The
report names each check that is off.

What a finding does to your pull request is set in your
[policy](/docs/concepts/verdicts). By default, a failed migration or a lock held for
more than two seconds fails the check. A table rewrite and a lint finding only warn.

## The migration run

Antifailure makes a new branch of the masked copy, applies the migrations that
production does not have yet, and deletes the branch. It decides which are new from
the migration history in the copy. Each statement is timed on its own:

```
Migrations rehearsed: 2 pending, 1m34s in total.
      12ms  ALTER TABLE orders ADD COLUMN currency text
    94.1s   UPDATE orders SET currency = 'usd'
```

It also reports each table that Postgres rewrote, which copies every row while
nothing can read the table. This needs a superuser. Many hosted databases do not
allow that, and the report then says so.

Antifailure looks at the locks every 50 milliseconds and counts the time between two looks
that saw the same transaction hold the table. The time covers every lock on the table
together. The report names the strongest one, and that one may have been held for less.

The time can be short, by about 50 milliseconds plus the time one look takes for each
transaction. So sixty transactions of 45 milliseconds each can add up to 0. If there was no
look for more than 250 milliseconds, the report says for how long. If that is also as long as
your `fail_ms`, or if the connection that looks was lost, the locks count as not checked. The
report then does not say ready to merge, and `policy.unevaluated` decides whether the check
fails. With `unevaluated: ignore` the report only keeps the note. A lock shorter than 250
milliseconds can go unseen without a word, so do not rely on a lower `fail_ms`.

When the rehearsal applies the SQL files itself, it reads the locks once more before each
`COMMIT`, and the wait for that is not counted. A table that no two looks saw the same
transaction hold is listed as "not seen long enough to time":

```
Locks held while the migrations ran:
  orders   for at least 1.2s, the strongest was AccessExclusiveLock, with another session waiting on it
```

A migrate command of your own commits when it wants, so a lock it holds only briefly can be
missed. When no sample saw a lock, the report says the locks were not observed. That does
not mean that none was taken.

### When a migration fails

If a migration stops the app from starting, `af ci` and `af test` also start the previous
version on the same masked data. There are three answers:

- **Not ready to merge.** The previous version starts, and masking can't explain the error.
  The default `migration_failed` policy blocks the merge with exit code `8`.
- **Could not tell, because of a masked value.** The migration may only fail because a
  value was replaced. The report names the columns.
- **Could not tell, because the copy stopped.** The test copy lost its connection or ran
  out of space. The report says what stopped it and how to try again.

Fetch the base branch and its history, or the previous version can't be started.

What the check looks at depends on the error:

| Error | What decides |
| --- | --- |
| Syntax error, missing table | The error alone. No masking check is needed. |
| Value too long, number too large | The columns in the failing line of the migration file, or its tables when the columns aren't clear. |
| Failed conversion, such as text to a number | Counts only when the hidden value can't be the reason. The report leaves the value out. |
| New key, index or `CHECK` | The definition in the failing statement. An index on an expression, a subquery or a function that reads other data leaves the result open. |
| No space, no memory, too many connections | Asked again in a new session. Only a limit that the server confirms counts as a problem of the copy. |

A migration that raises one of those last errors itself still fails, and so does one that hits a
timeout it set. When Postgres reports a limit that nobody can confirm, the stricter of
`policy.migration_failed` and `policy.unevaluated` applies, and the exit code isn't `0` even if both only
warn.

Locks measured before the failure still count. Records are compared for the files that
finished. Query plans aren't compared on a copy that is only half migrated.

### Who has to wait

The report says what nobody could do with a table, and for how long:

```
Who has to wait while the database changes:
  Nobody can change orders for at least 4.2s while this change runs.
    migrations/0007_index.sql, line 3: CREATE INDEX orders_note ON orders (note).
    Instead: Use CREATE INDEX CONCURRENTLY, outside a transaction.
```

There are three cases. A table that nobody can read or change is the worst. A table that
nobody can change can still be read. An `UPDATE` only stops people who want to change the
same rows, so it never fails the check.

When a wait was measured, the [lint rule](#the-lint-rules) for the same statement is part of it, so
one statement is one finding. If your policy makes that rule fail, the wait fails too.

Your limit is for the time in which the migration held the lock. Sometimes a migration has to
wait for a long query first, and everybody who comes later stands behind the migration. The
report says so and names the query. That part only warns, because your change is not what is slow.

The file and the line are found by the text of the SQL. Rails, Django, Knex and Alembic
write the SQL themselves. There the line is the call with the same table and names. When two
places fit equally well, the report names none of them.

The time is measured on the safe database copy. If your real table is bigger, it takes longer there.

### Time limits of production

Many production databases stop a statement that takes too long, with `statement_timeout`. The copy
has no such limit, so a slow statement finishes there and is stopped in your deploy. When Antifailure
makes the copy, it reads the `statement_timeout` that its own login gets in production. It then
compares each statement of your migration with it. The finding is named `migration_time_limit`:

| Time on the copy | Result |
| --- | --- |
| Over the limit | `policy.migration_failed` decides. By default the check fails. |
| Half the limit or more | A warning. The copy has the server to itself, and production is busier. |

If your migration sets a `statement_timeout` of its own, production uses that one, so nothing is
reported for the statements after it.

Your deploy may migrate with another login. If some logins in production have a longer limit of their
own, or none, the check warns and does not fail. It also warns when Antifailure cannot read whether
such logins exist, and when only one login has the limit. The copy keeps no names of logins.

Your migration tool can set a limit when it connects, and the test may not see that. Put
`SET statement_timeout` into the migration, and the test counts it.

Copies from before this check have no limit recorded. Run `af golden refresh` once. Copies on RDS,
Aurora, Cloud SQL and Azure do not record it yet. A
[smaller copy](/docs/concepts/subsetting) finishes sooner than production, so a time under the
limit proves less there. For Rails, Django, Alembic and Knex only schema changes are compared.

### Records before and after the migration

The rehearsal counts every row in each ordinary table. If the row count stays
the same, it also counts filled values in columns that still exist. Fewer rows
or fewer filled values fail the default `migration_failed` policy. Removing a
table that held rows counts as a loss when the rehearsal finishes. The report
names tables it could not check, including partitions and tables that took
too long to count. A value is filled unless it is SQL null, so empty text
counts as filled. The comparison skips generated columns.
A table that is rebuilt, or swapped for another one with the same name, does not
count as a loss when it has as many rows as before.

If records should have been counted and were not, the report has the finding
`migration_record_not_checked`, and `policy.unevaluated` decides whether the check
fails. This happens when another session still had an open transaction, when the
migration hid a table from the login that counts, and when it removed a table that
nobody had counted.

For an intentional cleanup, put `-- antifailure: removes records from archive.orders because the retention period ended` on its own line in a pending SQL migration.
The named table gets a warning instead of a failure, and you can omit the schema only if exactly one table has that name.

### Records of an app that migrates when it starts

Some apps run their own migrations when they start, and some seed commands run them. The rehearsal
cannot see those records go. So `af ci` does what a deploy does. It starts the version before your
change on a database of its own. Then it starts your change on that same database, and compares the
records before and after.

`af ci` does this when your change touches a migration or a schema file, or when the database
of your change is not the same as the one of the version before it. The records are counted before any
workflow runs. Records that the old version also loses, each time it starts, do not count as a loss.
What Antifailure removes itself, such as real sessions and the references to them, does not count either. Other values in the same table still do.

A table with fewer records is a loss. So is a column with fewer filled values, and a filled column
that is gone. When a table is still changing at the end of the count, a loss there is a warning,
because the app may clean it up by itself.

The filled values of each record are compared too, by primary key and inside the database. Two
changes are a loss:

- values that were emptied
- values that were cut short because they are too long for the new type of their column

Any other changed value is a question at the top of the report, "Did you mean to?", and does not fail
the check. A clean up that makes values shorter is one of those. The same comparison runs in the
migration rehearsal.

Nothing is said about a column that the old version also changes at every start. The same is true
when records only got new keys, or when a column got a longer text type, a number type that fits the
same number, or `jsonb` for the same JSON. With other new types the report can ask although the value
means the same, like text that became a time or a boolean. When two records exchanged their values,
the report asks. When a trigger of the table writes the column, or when the table has another primary
key now, the report says that the values were not checked.

In a table without a primary key, af can only tell whether every old record is still there. If one is
not, the report says that the values were not compared. When a very large table takes too long, only
its first 100,000 records are compared, and the report says so. It never shows a value.

A service without a port does not say when it is ready. With one of those, `af ci` counts for at least
20 seconds after each start when your change touches the database schema, and for 5 seconds otherwise.
It does not see a migration that begins later.

For an intentional cleanup, add the same line in your change. In a code file, put it behind the
comment sign, such as `# -- antifailure: removes records from orders because the retention period ended`.

The report says "not compared", with the reason, when the version before your change ran with other
settings or did not start. It says so too when your seed command uses a file that is not in git, other
than installed packages, because the old version has no such file. The database holds masked data, so a migration that picks records by a
masked text can find none of them there.

### Exit codes

| Outcome | Code | Exit |
| --- | --- | --- |
| The migrations ran | none | `0` |
| A migration failed | `AF-DB-030` | `5` |
| A record loss failed the project policy | `AF-DB-031` | `8` |
| The previous release broke on the new schema | `AF-DB-032` | `8` |
| The migrations could not be run, or no migration tool was found | `AF-DB-033` | `7` |

```
AF-DB-030 Your migrations failed on the test database: relation
"users_email_key" already exists
```

If no tool is found, set `database.migrations.dir` to your migrations directory. To
skip the check on purpose, pass `--no-rehearsal` for one run or set
`insights.migration_rehearsal: false`. Both exit with `0`. `-o json` uses the same exit
codes.

## The lint rules

These rules read your migration and name statements that are risky on a real table.
Each finding shows the table's row count. It also has a fixed identifier such as
`LINT-004`, listed in the [lint findings reference](/docs/reference/lint-findings).
Nobody uses a table yet while the file that creates it runs. So an index, a new column, a constraint
or another type is no finding when the same file creates the table. This is so in a file of plain
statements. When the file also has a function, a trigger, a `DO` block, a `SELECT`, a renamed table or
a `COMMIT` before its end, the table counts as one in use. It does so too when the file changes rows
and also locks a table in use, or points a foreign key to one, because that lock then lasts longer.

| Rule | Why it matters | What to do |
| --- | --- | --- |
| **No `lock_timeout`** | If the statement waits for a lock, every later query on that table waits behind it. | Run `SET lock_timeout = '3s'` before the first statement, and retry the deploy if it fails. |
| **NOT NULL column added with no default** | Postgres refuses it on a table with any rows. | Add it nullable, backfill in batches, then add the constraint `NOT VALID` and validate it separately. From Postgres 11 a constant `DEFAULT` also works and does not rewrite. |
| **NOT NULL set on a column that already exists** | Reads every row while an `ACCESS EXCLUSIVE` lock blocks all use of the table. | Add `CHECK (col IS NOT NULL) NOT VALID`, run `VALIDATE CONSTRAINT` separately, then `SET NOT NULL`. Postgres 12 and later then skip the scan. |
| **Column type change that rewrites the table** | Copies every row under an `ACCESS EXCLUSIVE` lock. `int` to `bigint` is the common case. When a `CHECK` names the column, Postgres reads every row again even if it keeps them. | Add a new column, backfill, switch reads and writes to it, then drop the old one. |
| **Change that writes the whole table again** | A new `serial`, identity or `STORED` column has a value of its own in every row. Postgres writes the whole table again under an `ACCESS EXCLUSIVE` lock. | Add a plain column, set its default in a second statement, and fill the old rows in small steps. |
| **Index built without `CONCURRENTLY`** | Blocks every insert, update and delete until the index is built. | `CREATE INDEX CONCURRENTLY`. It cannot run inside a transaction. If it fails, drop the invalid index and try again. |
| **Index dropped without `CONCURRENTLY`** | Takes an `ACCESS EXCLUSIVE` lock on the table, and can wait a long time for it. | `DROP INDEX CONCURRENTLY`. It cannot run inside a transaction. |
| **Index rebuilt without `CONCURRENTLY`** | `REINDEX` blocks writes to the table for the whole rebuild. | `REINDEX CONCURRENTLY`, from Postgres 12. If it fails, drop the index that ends in `_ccnew` and try again. |
| **Foreign key added without `NOT VALID`** | Checks every row and blocks writes to both tables. | `ADD CONSTRAINT ... NOT VALID`, then `VALIDATE CONSTRAINT` separately. |
| **CHECK constraint added without `NOT VALID`** | Checks every row under an `ACCESS EXCLUSIVE` lock. | `ADD CONSTRAINT ... CHECK (...) NOT VALID`, then `VALIDATE CONSTRAINT` in a second migration. |
| **Unique constraint that builds its index in place** | Builds an index under an `ACCESS EXCLUSIVE` lock. | `CREATE UNIQUE INDEX CONCURRENTLY`, then `ADD CONSTRAINT ... UNIQUE USING INDEX`. The index takes the constraint's name. |
| **Rows changed in the same transaction as the schema** | The schema lock is held until all the rows are changed. | Put the row change in its own later migration, and run it in batches. |
| **Column renamed while something still reads it** | Instances of the old release still ask for the old name during the deploy. | Add the new column, write to both, move the readers, then drop the old one. |
| **Column dropped while a view still selects it** | Postgres refuses it. With `CASCADE` it also drops the view. | Change or drop the view first, in its own migration. |
| **`VACUUM FULL`** | Copies the table under an `ACCESS EXCLUSIVE` lock, and needs free disk for the table and its indexes. | Plain `VACUUM` does not block. To shrink the file, use `pg_repack`. |
| **`CLUSTER`** | Rewrites the table under an `ACCESS EXCLUSIVE` lock, and the order is not kept afterwards. | `pg_repack --order-by`, or an index that covers the query. |
| **Table dropped** | The rows are gone, and instances of the old release may still read the table. | Deploy code that stops reading it. Then rename the table, and drop it a release later. |
| **Table truncated** | Removes every row at once under an `ACCESS EXCLUSIVE` lock. | Check that you want this in production. To reload a table, truncate and load in one transaction. |

**The check runs each file in a transaction.** A statement that Postgres refuses there, such
as `CREATE INDEX CONCURRENTLY`, runs on its own. It still fails inside a `BEGIN` of your own
file, and in a Drizzle migration, because Drizzle runs everything in one transaction. Two
cases pass here and can fail in your deploy: Prisma before 7.4, and Flyway without `mixed`.
Both need such a statement to be alone in its file.

The check refuses statements that can change more of the server than this copy, and says so:
`ALTER SYSTEM`, creating or dropping a database, and `ALTER DATABASE` for anything other than
a setting on the database it runs in. A rule fires on a table of any
size. Safe changes, such as `varchar` to `text`, are not reported.

The `lock_timeout` rule fires once per migration run. A timeout set on the role or
database also counts. A `SET` counts only if it is still in effect when the lock is
taken. `ALTER ROLE` and `ALTER DATABASE` do not cover the migration that runs them.

## The rolling deploy check

During a deploy, your previous release runs against the new schema for a while. If it
still reads a column you dropped, those requests fail. Antifailure builds the previous
release and starts it on a copy of the database, with the schema it was deployed on. It opens
the first page of each workflow, applies your new migrations while the release runs, and then
runs its workflows. For Rails, Django, Alembic and Knex, the service's `migrate` command
applies them.

If the new migrations could not be applied, the result is `blocked`. The report then lists it
as something nobody could check, and does not say ready to merge. A failure looks like this:

```
Rolling deploy compatibility:
  the previous release is ac5f6d8912ab, the merge base with origin/main
  FAIL        browse-customers
              It passes against a branch of the same database copy carrying
              the schema that release was deployed against, so this
              branch's migrations are the difference.
              ac5f6d8912ab still reads customers.email, which this migration
              dropped.
              customer list: ERROR: column "email" does not exist (SQLSTATE 42703)
              ALTER TABLE customers DROP COLUMN email
```

A failed workflow is run again on a branch without your migrations. This shows whether
your migrations are the cause:

| With your migrations | Without them | Result |
| --- | --- | --- |
| fail | pass | `fail` |
| fail | fail | `unverified`: the workflow does not pass on that release anyway |
| fail | could not run | `unverified` |
| pass or flaky | not run | `pass` |
| blocked | not run | `blocked` |

If the image does not build or the commit cannot be found, the check is `blocked`,
exits with `0`, and says why. In GitHub Actions, set `fetch-depth: 0` on
`actions/checkout`, or the previous commit is missing.

In `af ci` and the `rehearse_migration_safety` agent tool, a `fail` is a finding named
`rolling_compatibility`. It stops the merge. Set `policy.rolling_compatibility` to `warn`
to report it only. If the check is `blocked` or `unverified`, the report gives the reason
and does not say that the change is ready to merge.

`when` decides if the check runs:

| Value | What it does |
| --- | --- |
| `risky` | The default. Runs when a migration could break the old release. |
| `always` | Runs every time. |
| `never` | Off. |

A migration that the previous release already has does not count.

An app can also run its own migrations with a command, and keep no migration files that
Antifailure knows. Then the command runs first and the previous release starts afterwards.
Antifailure looks for each statement in the code of both versions, to see which ones are
new. If the previous release refuses to start on a newer database, the check is `blocked`.
If nobody could sign in, a pass covers only the pages without sign-in. When the previous
release still names a column or table that you dropped, the check is then `blocked` too, and
the report shows the files. The same goes for a stricter rule, such as `NOT NULL`, because
a visitor hardly writes anything.

Risky means a dropped or renamed column or table, a dropped view, a type change, a new
`NOT NULL` column with no default, a `SET NOT NULL`, a dropped default, or a new
constraint. The check adds one image build and one environment, which can double the
time of a run.

`against` decides which commit is the previous release:

| Value | Commit |
| --- | --- |
| `merge-base` | The default. The commit your branch started from. |
| `previous-commit` | The parent of your latest commit. |
| anything else | Any git revision, such as `v2.4.0`. |

`--against` changes it for one run.

## What users notice during a migration

A lock is hard to picture. This command shows what your users would notice:

```sh
af up
af insights live
```

It starts the release that runs today on a copy of the database of its own. It opens the
pages of that release about three times a second, runs your new migrations in the middle, and
goes on for a few seconds afterwards. The first line is the answer, and the last line repeats
it with the exit status:

```
FAILED: Visitors have to wait. /orders stood still for 2.3 seconds while orders was closed.
The limit is 2.0 seconds.
```

Below it are the pages that stood still, the ones that failed, the ones that still answered, and the
tables that were closed, with the line of your migration that closed them when it can be found.

| Exit status | What it means |
| --- | --- |
| `0` | No page waited and no table was closed for longer than the limit, or your change has no new migration. |
| `8` | A page or a table was closed for too long, or a page failed that worked before. |
| `5` | The migration failed. |
| `7` | Nobody can tell. The report names the reason. |

The limit is `policy.migration_lock.fail_ms`, which is 2 seconds unless you change it. The whole
time that a visitor waits longer than usual counts, also the queue after the table is open again.
When a lock was so close to the limit that it could have been longer, the answer is `7`.
Antifailure looks at the locks about 20 times a second. So with a limit under 150 milliseconds every
lock that it sees gives `7`, and a limit of 50 milliseconds or less never passes.

The command opens the start pages of your workflows and the `GET` routes of your `load` block, 10
pages at most. Choose others with `--route`:

```sh
af insights live --route /orders --route /products
```

It does not open a start page that is in `load.unsafe_routes`.

Each page is compared with itself from before the migration. A page that was already slow or
broken then is not judged, and neither is one that nobody opened while a table was closed.

The locks of your app are not blamed on the migration. Antifailure runs SQL files itself, and
gives your own migration command the variable `PGAPPNAME`, so that the database shows which
connections are the migration's. Some tools ignore it and use a name of their own, and a SQL file can
open another connection, with `dblink` for example. When a table is then closed for too long, nobody
can tell who did it, and the answer is `7`. A command that ignores the name never passes when its
tool also keeps no list of its migrations that Antifailure can read, because nobody can tell that
the command changed anything.

The answer is also `7` when the whole file ran together with the part that undoes it, or when
nothing shows whether your deploy runs what undoes a migration. [Where the migrations are
found](#where-the-migrations-are-found) lists these cases.

The outgoing calls of that release follow the same [egress rules](/docs/concepts/egress) as in
every other run. The copy and everything else is removed at the end.

What it does not show:

- It is one run on one computer. The times differ from run to run, so a time close to the limit
  can be over it the next time.
- Your database copy can be smaller than production, and then a migration is quicker here than
  it will be there. A copy made from a seed or from a part of your data can show a problem, but
  it never passes.
- It only opens pages, as a visitor who is not signed in. It does not save anything, and it does not see
  pages that need a login. A table that cannot be written to is still reported.
- A page can answer `200` and show an error. Antifailure only compares the size and the type of the
  answers. When one of them is very different from the answers before the migration, the answer is `7`,
  also when it was only different for a moment. A smaller difference is not seen.
- A page that comes from a cache still answers when the query behind it is broken.
- It does not count how many people use your app, and production can have slow queries of its own
  that the migration has to wait for.

It is not part of `af ci`.

## Slower queries

Antifailure reads the queries your app ran from `pg_stat_statements`, so you do not
list them.

### Without a saved report

When your change touches the app, `af ci` also starts the version before your change. Both
versions get the same data and run the same workflows. `af ci` counts the queries of both
while the workflows run. It names:

- a query that runs `regression_factor` times more often, and at least 10 times more
- a new query that runs 10 times or more
- a query that reads at least 10 times as much of the database each time, and at least 100
  blocks more. This often means that it no longer uses an index

When `af ci` finds such a query, it watches for 10 seconds in which nobody uses the app. A
query that also runs then belongs to a worker or a timer. It is named only when it runs more than
twice as often, because a timer can go off once more in one of the versions.

It names 20 queries at most. It does not compare how long a query takes, because the two
versions share one computer.

The three clearest ones are at the top of the report, as a question to you. These are
queries that read much more, and queries that run at least 100 times more. The others are
in the folded part. How much a query reads is not compared when a table has another size in
one of the versions, or when Postgres cleaned or measured it in only one of them.

Sometimes the two counts cannot be compared fairly. The report then says "query counts are
not compared" and gives the reason. This happens when:

- the version before your change did not start, or is the same commit
- a workflow failed, needed a second try or took other steps in one of the versions
- the workflows ran beside a load test
- your project uses exploration, because it takes a different way each time
- an access check did not run on your change
- Postgres could not give the counts
- every service runs a published image, because then both versions run the same code
- less time was left than your version took

Both versions run with the settings of your change. When you edit `antifailure.yaml` or
`.env`, the report says that it cannot show the queries a new setting adds.

A change that touches only text, tests or styles does not start a second version, so
nothing is compared.

### With a saved report

Compared with the saved report, Antifailure names:

- a query that runs `regression_factor` times more often
- a query whose average time grew by that factor, and by at least `regression_min_ms`
- a query the base branch did not run

`regression_min_ms` does not apply to how often a query runs, so an N+1 of fast queries
can still be reported. Only the 20 queries that took the most time in total are compared.
`af insights --limit 50` compares 50. The `pg_stat_statements` extension must be available. If it is not,
the report says so.

## Changed query plans

Antifailure runs `EXPLAIN` for the same queries before and after your migrations, on the
same rows. It compares queries of up to 160 characters, and queries with parameters need
Postgres 16. The report does not list the queries it skipped. It reports a table that is now read from end to end, an index that is no
longer used, and a cost estimate that grew by more than `regression_factor`:

```
Query plans that changed:
  a table is now read end to end
    orders is now read end to end. It was reached by index before, and it holds
    about 40000000 rows. The index it used to use is orders_user_id_idx.
    SELECT id, status FROM orders WHERE user_id = $1
```

A full read of a table smaller than `large_table_rows` is not reported.

## Where the migrations are found

| Tool | Migrations read from | Applied versions read from |
| --- | --- | --- |
| Prisma | `prisma/migrations/<name>/migration.sql` | `_prisma_migrations.migration_name` |
| Supabase CLI | `supabase/migrations/*.sql` | `supabase_migrations.schema_migrations.version` |
| Drizzle | the directory beside `meta/_journal.json` | the newest `created_at` in `drizzle.__drizzle_migrations`, or the table `drizzle.config` names |
| Flyway | `db/migration`, `sql`, or `src/main/resources/db/migration` | `flyway_schema_history.version` |
| golang-migrate, sqlx | the same directories as plain SQL | `schema_migrations.version`, `_sqlx_migrations.version` |
| dbmate, goose, sql-migrate, node-pg-migrate | the same directories as plain SQL | `schema_migrations.version`, `goose_db_version.version_id`, `gorp_migrations.id`, `pgmigrations.name` |
| Plain SQL | `migrations`, `db/migrations`, `sql/migrations`, or any directory of numbered files such as `0042_add_index.sql` | `schema_migrations` or `migrations` |
| A directory you set | `database.migrations.dir` | `database.migrations.table`, or the tables of the three rows above |
| Rails, Django, Alembic, Knex | the tool runs in the service's image | the tool's own history table |

Plain SQL runs in the order of the file names. With golang-migrate, sqlx, goose, sql-migrate
and node-pg-migrate the number in front decides, as in the tools, so `10_items` comes after
`9_users`. Antifailure recognizes a tool by its lines in the files, which the next paragraph
names, and otherwise by its history table. A script of your own with a history goes by name,
whatever the files say. Without lines and without a history, it goes by number when every
numbered file ends in `.up.sql` or `.down.sql`. In a directory you set, the names always
decide.

What undoes a migration does not run, because a deploy does not run it either. That is the
part of a file below dbmate's `-- migrate:down`, goose's `-- +goose Down`, sql-migrate's
`-- +migrate Down` or node-pg-migrate's `-- Down Migration`, a file that ends in `.down.sql`
when the same migration has one that ends in `.up.sql`, or a file such as `U2__orders.sql` in
one of the Flyway directories above. The lines count only when every numbered file in the
directory has the line for the way forward, such as `-- migrate:up`, and the history table, if
there is one, has exactly the columns of that same tool. Otherwise the whole file runs, and the
report says so. sqlx and golang-migrate, for example, send a file with dbmate's lines whole.

To a script of your own such a line is a comment, and a `.down.sql` may be a file like any
other. So with a history table that is not exactly the one of golang-migrate or sqlx, a
`.down.sql` runs too, unless your script has passed over one: the base branch has both files of
a migration, and the history holds only the one that ends in `.up.sql`.

Sometimes nothing shows whether your deploy runs what undoes a migration. Then it is left out,
and the report names the file and does not say "ready to merge". That is so when

- your script has a history table and the base branch cannot be read,
- your script writes only numbers down, which does not say which of the two files has run,
- your script has passed over a `.down.sql`, and your change adds or edits one. The old file can
  also be merged and not deployed yet, and then the next deploy runs both,
- node-pg-migrate keeps the history, because how it is started decides about a `.down.sql`,
- the copy has tables and no history of migrations, although each of these tools keeps one,
- the copy has a second history next to the one of the tool, or another table with the names of
  your files in it, also as part of a path, so the one of the tool can be a leftover,
- there is no history, your change adds a `.down.sql`, and the directory also has numbered
  files that end in neither `.up.sql` nor `.down.sql`,
- there is no history, and your change adds the project's first `.down.sql`, for a migration
  that the base branch already has.

Antifailure sends the SQL itself, so it does not notice when the tool would refuse a file.
goose and node-pg-migrate, for example, refuse a new file whose number is lower than one
that has run.

Without a production database, your copy starts empty, so it has no history. Antifailure
then applies the migrations that your base branch already has first, and tests only the
ones your change adds. The report says how many it left out. An old migration that you
edited or renamed counts as new, and so does every one after it. If the base branch cannot
be read, all of them count as new. With a production database, everything that has not run
there is tested.

Monorepos work too. If there are several candidates, the one inside a service's `path`
wins, and then the one nearest the root. If you apply SQL files with your own script, set
the directory, so the check does not have to guess. See
[the manifest reference](/docs/reference/manifest#migrations).

These directories are never searched: `node_modules`, `vendor`, `examples`,
`example`, `testdata`, `fixtures`, `fixture`, `dist`, `build`, `target`, `tmp`,
`docs`, `__pycache__`, and any name that begins with a dot.

For Rails, Django, Alembic and Knex, Antifailure runs the service's `migrate` command
inside the service's image. The connection string is in the variable that
`database.url_env` names. With the Docker provider, that container can reach only the
database. With a hosted database it can also reach the internet. Statement times for these
tools are only in `af insights -o json`, only for schema changes, and need a superuser. The
text report says that nothing is pending.

Related: [verdicts](/docs/concepts/verdicts),
[masked copies](/docs/concepts/goldens), [load testing](/docs/concepts/load),
[invariants](/docs/guides/invariants).
