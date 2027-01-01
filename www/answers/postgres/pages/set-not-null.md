---
title: SET NOT NULL on a big Postgres table without blocking reads
description: SET NOT NULL reads every row while the table is locked. A checked constraint first makes it instant. Measured on 10 million rows, Postgres 15 to 19.
change: Set NOT NULL on a column
compare: not-null-direct, not-null-check-first
related: add-check-constraint, add-column-with-default, add-uuid-column
---
**`SET NOT NULL` reads the whole table, and nobody can use the table meanwhile.** On 10 million rows
reads waited {{read not-null-direct}}. Add a `CHECK` constraint and validate it first, and the same
change makes nobody wait.

{{chart not-null-direct not-null-check-first}}

## What we measured

{{measured not-null-direct not-null-check-first not-null-not-valid}}

This table was in memory. A table that has to come from disk takes longer to read, and the lock is
held for all of it.

## The way that works on every version

{{steps not-null-check-first}}

Step 3 took {{step not-null-check-first 3}}, against {{step not-null-direct 1}} without the constraint.
Postgres has been able to use the constraint like this since version 12.

Give each step its own transaction. A lock is kept until the transaction ends, so in one transaction the
strong lock of step 1 would stay for all of step 2, and you would be back where you started.

Do not put steps 3 and 4 into one `ALTER TABLE` statement. Drop the constraint after `NOT NULL` is set.

## Shorter, from Postgres 18

Postgres 18 can add the `NOT NULL` itself without checking old rows:

{{steps not-null-not-valid}}

You end with a real `NOT NULL` column and nothing to clean up. On Postgres 17 and older the first
statement is a syntax error.

## If a row is still empty

{{refused not-null-has-nulls}}

The SQLSTATE is `{{code not-null-has-nulls}}`. The message does not say which row. Count them, then fill
them in batches:

```sql
SELECT count(*) FROM orders WHERE email IS NULL;
```

Make sure first that your app no longer writes empty values. If it does, new ones appear while you fill.
Step 1 above stops that for you: from then on, a write without a value is refused.

## Find out before you merge

Whether this statement works depends on your data. One old row without a value stops the deploy, and a
test database does not have that row. Antifailure runs the migration on
[a masked copy of your real data](/docs/concepts/masking), where empty values stay empty, so it fails
there first.
