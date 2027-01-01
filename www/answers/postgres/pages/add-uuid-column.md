---
title: Add a uuid column to a big Postgres table in batches
description: ADD COLUMN with DEFAULT gen_random_uuid() rewrites the table and blocks reads. The seven steps that avoid it, each with its measured time on 10 million rows.
change: Add a uuid column
compare: add-uuid-direct, add-uuid-safe
related: add-column-with-default, set-not-null, change-integer-to-bigint, create-index
---
**Do not add a uuid column with its default in one statement on a big table.** On 10 million rows it
locked the table for {{took add-uuid-direct}}, and every read waited. In steps, no read waited longer
than {{read add-uuid-safe}}. The steps take longer in total: {{took add-uuid-safe}}.

{{chart add-uuid-direct add-uuid-safe}}

## What we measured

{{measured add-uuid-direct add-uuid-v7 add-uuid-safe}}

## Why one statement is slow

{{sql add-uuid-direct}}

{{lock add-uuid-direct}}

Each row needs its own uuid, so Postgres cannot store one value for all of them, as it does for
[a constant default](/answers/postgres/add-column-with-default). It writes the whole table again, and it
holds the lock until the last row is done. The disk has to have room for a second copy of the table
and its indexes.

`uuidv7()`, which is built in from Postgres 18, does not change that. Its values sort roughly by creation
time, but Postgres still rewrites the table.

## The steps that keep the table in use

The loop assumes a nonempty table with positive integer IDs. It starts at 1 and adds 10,000 to
each batch start. For IDs near the integer limit use wider arithmetic, or the upper bound can overflow.

{{steps add-uuid-safe}}

Run step 3 outside a transaction. It commits after each batch, and Postgres refuses a `COMMIT` in a
`DO` block that is inside a transaction. Most migration tools open one for you, so switch it off for
this file.

## What the fill costs

The fill is an update of every row, so it leaves an old version of each row behind. It wrote
{{log add-uuid-safe}} of log, against {{log add-uuid-direct}} for the single statement. Watch how far
your replicas are behind, and make the batches smaller or pause between them if they cannot keep up.
Run `VACUUM orders` afterwards so that the space can be used again.

A write to a row in the current batch waits until that batch commits. The longest such wait was
{{write add-uuid-safe}}. Try smaller batches if that wait is too long.

## If the column has to be unique

Add the index as its own step after the fill, with `CREATE UNIQUE INDEX CONCURRENTLY`. See
[Add a unique constraint](/answers/postgres/add-unique-constraint).

## Did the fill miss any orders?

```sql
SELECT id FROM orders WHERE public_id IS NULL ORDER BY id LIMIT 10;
```

After step 3, expect no rows. If you see an ID of 0, for example, the loop never reached it.
Adjust the range and fill only rows where `public_id IS NULL` so you keep IDs already shared with
customers. Check new inserts too: an explicit null bypasses the default.

## Find out before you merge

The single statement passes every test on a small table. Antifailure runs your migration on a masked
copy of your real data and [fails the check when a table is locked for more than two
seconds](/docs/concepts/insights), unless you set another limit.
