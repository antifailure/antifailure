---
title: Change integer to bigint in Postgres in stages
description: ALTER COLUMN TYPE bigint rewrites the table and blocks reads. How to move a primary key in eight steps, each with its measured time on 10 million rows.
change: Change integer to bigint
compare: bigint-key, bigint-key-safe
related: change-varchar-length, add-uuid-column, create-index, change-timestamp-to-timestamptz
---
**Changing `integer` to `bigint` writes the whole table again, and nobody can read it meanwhile.** On 10
million rows the primary key took {{took bigint-key}}. With a second column and a swap, no read waited
longer than {{read bigint-key-safe}}, but the work took {{took bigint-key-safe}} in total.

{{chart bigint-key bigint-key-safe}}

## What we measured

{{measured bigint-plain bigint-key bigint-key-safe}}

## Why it is slow

{{sql bigint-key}}

{{lock bigint-key}}

An `integer` takes 4 bytes in the row and a `bigint` takes 8. So every row has to be written again, and
every index has to be built again, also the ones on other columns. All of that happens under one lock.

## How long you have

An `integer` ends at 2,147,483,647. After that every insert fails with `integer out of range`, or with
`nextval: reached maximum value of sequence` when the sequence is an integer too. See how far you are:

```sql
SELECT last_value, round(100.0 * last_value / 2147483647, 1) AS percent_used
FROM orders_id_seq;
```

## The steps that keep the table in use

This example uses a sequence default, not an identity column. The loop assumes a nonempty table
with positive IDs. Near 2,147,483,647, use `batch::bigint + 10000` for its upper bound so the addition
does not overflow. Run steps 4 and 5 outside a transaction block: the loop commits each batch and
`CREATE INDEX CONCURRENTLY` cannot run inside one. Step 8 needs the table to itself.

{{steps bigint-key-safe}}

After step 8 the table has `id` as `bigint` and the old values in `id_old`. Drop `id_old` once you are
sure. [Dropping a column does not touch the rows](https://www.postgresql.org/docs/current/sql-altertable.html).

## What to check first

- **Foreign keys.** If another table points at this key, `DROP CONSTRAINT orders_pkey` is refused until
  that foreign key is gone. Change the column in the other table in the same way first, and add the
  foreign key again [with `NOT VALID`](/answers/postgres/add-foreign-key).
- **Room.** The copy updates every row, so the table grows until `VACUUM` has cleaned up. The steps wrote
  {{log bigint-key-safe}} of log.
- **Your code.** JavaScript drivers often return a `bigint` as text, because a JavaScript number is exact
  only up to 9,007,199,254,740,991. A test that compares `id === 5` can start to fail.
- **Views.** A view that names the column keeps following the old column after a rename. Create it again.

## When the short way is fine

If the table is small or you can stop the app for a moment, use the single statement. One million rows
took {{took bigint-key@1m}} here. Set `lock_timeout` so that it does not sit behind a long query.

## Do the keys match before the swap?

```sql
SELECT id, id_new
FROM orders
WHERE id_new
      IS DISTINCT FROM id
LIMIT 10;
```

Pause before step 8. Expect no rows. Unlike `<>`, this comparison also finds a missing copy.
A unique index can accept the wrong ID as long as it is unique. If any pair differs, check the
trigger, correct the copies and run this check again before renaming either column.

## Find out before you merge

Antifailure runs your migration on a masked copy of your real data, and then uses your app on the result.
So you see [how long the table was locked](/docs/concepts/insights), and also whether your code can
handle the new type.
