---
title: Create an index in Postgres without blocking writes
description: CREATE INDEX blocks every write until it is done. CONCURRENTLY does not. Both measured on 10 million rows, plus how to repair an invalid index.
change: Create an index
compare: index-direct, index-concurrently
related: add-unique-constraint, add-foreign-key, add-uuid-column
---
**`CREATE INDEX` lets reads through, but every write waits until the index is built.** On 10 million rows
writes waited {{write index-direct}}. With `CONCURRENTLY` the longest write took
{{write index-concurrently}}, and the build took {{took index-concurrently}} instead of
{{took index-direct}}.

{{chart index-direct index-concurrently}}

## What we measured

{{measured index-direct index-concurrently}}

The index is on a `timestamp` column whose values are already in order, which is the quickest kind to
build. An index on text takes longer: the one on
[Add a unique constraint](/answers/postgres/add-unique-constraint) is on the same table.

## The two statements

{{sql index-direct}}

{{lock index-direct}} It stops `INSERT`, `UPDATE` and `DELETE`, but not `SELECT`.

{{sql index-concurrently}}

{{lock index-concurrently}} Reads and writes go on. Another concurrent build on this table must wait.

`CONCURRENTLY` reads the table twice. Before each pass and at the end it also waits for transactions that
are already open. One forgotten session that is `idle in transaction` can therefore hold up the build for
hours. Look for old ones first:

```sql
SELECT pid, now() - xact_start AS open_for, state, left(query, 60) AS query
FROM pg_stat_activity
WHERE xact_start < now() - interval '1 minute'
ORDER BY xact_start;
```

## It cannot run in a transaction

{{refused index-in-transaction}}

The SQLSTATE is `{{code index-in-transaction}}`. Most migration tools put each file in a transaction, so
you have to switch that off for this one:

- **Rails:** `disable_ddl_transaction!` and `add_index ..., algorithm: :concurrently`
- **Django:** `atomic = False` and `AddIndexConcurrently`
- **Alembic:** `with op.get_context().autocommit_block():` and `postgresql_concurrently=True`
- **Knex:** `exports.config = { transaction: false }`

Put nothing else in that file. If a second statement fails, the first one stays done.

## A failed build can leave an index behind

Here two rows had the same value, so the unique index could not be built:

{{refused index-invalid}}

## Is the index ready to use?

```sql
SELECT indexrelid::regclass
         AS name,
       indisvalid, indisready
FROM pg_index
WHERE indrelid =
      'orders'::regclass
  AND indexrelid =
      to_regclass(
        'orders_reference_idx'
      );
```

Use `orders_created_at_idx` for the timestamp example. A finished build should show two true flags.
No row means the named index was not found on this table. During a build, a false flag can be normal.

After a failure, `indisvalid = false` means queries cannot use the index. If `indisready` is true,
writes still maintain it. `IF NOT EXISTS` skips an existing name, even when the index is invalid.
Once the build has stopped, drop the failed index outside a transaction, fix the duplicates and retry:

```sql
DROP INDEX CONCURRENTLY
  orders_reference_idx;
```

## Find out before you merge

On a test database both statements are done before you notice. Antifailure reports a
[plain `CREATE INDEX` on a table that is in use](/docs/reference/lint-findings) as `LINT-005`. It also runs
the migration on a masked copy of your data, so you see how long your own table would be locked.
