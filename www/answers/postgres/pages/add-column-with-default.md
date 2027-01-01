---
title: Add a column with a default in Postgres without locking the table
description: A constant default or now() is instant on 10 million rows. A default like clock_timestamp() rewrites the whole table. Measured on Postgres 15 to 19.
change: Add a column with a default
compare: add-column-constant, add-column-clock
related: add-uuid-column, set-not-null, add-check-constraint
---
**Adding a column with a constant default is safe on a big table.** On 10 million rows it took
{{took add-column-constant}}. A default that gives each row its own value is not safe:
`clock_timestamp()` took {{took add-column-clock}}, and nobody could read the table in that time.

{{chart add-column-constant add-column-clock}}

## What we measured

{{measured add-column-plain add-column-constant add-column-now add-column-clock}}

## Why a constant is fast

{{sql add-column-constant}}

{{lock add-column-constant}} That is the strongest lock there is, but it is held for a moment only.

Postgres works the value out once and keeps it in the catalog, in `pg_attribute.attmissingval`. Old
rows are not touched. When a query reads one of them, Postgres adds the stored value. A row gets a
real copy the next time that it is written.

This has been so since Postgres 11. Advice to add the column empty, fill it and then set the default
is older than that. For a constant you do not need it any more.

## now() is fast too

`now()` is the start time of the transaction, so it is one value for the whole statement. Postgres
stores it like a constant. All old rows get the same time, which is the time of your migration and
not the time when the row was made.

## Which defaults rewrite the table

A function that can give a different answer for each row is called volatile. `clock_timestamp()`,
`random()`, `gen_random_uuid()` and `nextval()` are volatile. For those, Postgres writes every row
again and builds every index again, with the table locked. Ask Postgres which kind a function is:

```sql
SELECT proname, provolatile FROM pg_proc
WHERE proname IN ('now', 'clock_timestamp', 'random', 'gen_random_uuid', 'nextval');
```

`v` means volatile, so the table is written again. `s` and `i` are safe.

The same happens with a `serial` or identity column and with a stored generated column, because each
row needs its own value there as well.

## If you need a value for each row

Add the column empty, set the default for new rows, and fill the old rows in batches.
[Add a uuid column](/answers/postgres/add-uuid-column) shows each step with its time.

## NOT NULL without a default is refused

{{refused add-column-no-default-not-null}}

The old rows would have no value. Give the column a constant default in the same statement, or add it
empty and [set NOT NULL later](/answers/postgres/set-not-null).

## Even the fast one can block

The statement needs the table to itself for a moment. If a long query is using the table, your change
waits for it, and every later query waits behind your change. Give up early and try again instead:

```sql
SET lock_timeout = '3s';
ALTER TABLE orders ADD COLUMN region text NOT NULL DEFAULT 'eu';
```

## Find out before you merge

A test database with a hundred rows cannot show you the difference between these two defaults.
Antifailure runs your migration on a masked copy of your real data, and the report on the pull request
says [how long each table was locked](/docs/concepts/insights).
