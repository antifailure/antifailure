---
title: Add a unique constraint in Postgres with a shorter lock
description: ADD UNIQUE builds its index while reads and writes wait. Build the index first, then attach it. Both ways measured on 10 million rows, Postgres 15 to 19.
change: Add a unique constraint
compare: unique-direct, unique-using-index
related: create-index, add-foreign-key, add-uuid-column
---
**`ADD CONSTRAINT ... UNIQUE` builds an index, and even reads wait until it is ready.** On 10 million rows
of text that took {{took unique-direct}}. Build the index first with `CONCURRENTLY` and attach it.
Our longest read took {{read unique-using-index}}.

{{chart unique-direct unique-using-index}}

## What we measured

{{measured unique-direct unique-using-index}}

This is worse than [a plain `CREATE INDEX`](/answers/postgres/create-index), which at least lets reads
through. The work is the same, but `ALTER TABLE` takes the stronger lock:

{{sql unique-direct}}

{{lock unique-direct}}

## Build first, attach later

Run step 1 outside a transaction block. Step 2 still needs a brief exclusive lock on the table.

{{steps unique-using-index}}

The second step took {{step unique-using-index 2}}, because the index was there already. From then on the
index belongs to the constraint. If you give them different names, Postgres renames the index to the name
of the constraint.

The index has to be a plain one: a unique b-tree on columns, without a `WHERE` and without an expression.
You cannot attach any other kind, but a unique index on `lower(email)` protects your data without a
constraint too.

## If two rows are the same

{{refused unique-duplicate}}

Postgres names one pair and stops, with SQLSTATE `{{code unique-duplicate}}`. Find duplicates that
would break the default rule:

```sql
SELECT reference, count(*), min(id) AS first_id
FROM orders
WHERE reference IS NOT NULL
GROUP BY reference
HAVING count(*) > 1;
```

If this happens during step 1, an index that is not valid stays behind. Check its state before
you [remove the failed index](/answers/postgres/create-index). Fix the duplicates before rebuilding.

## Empty values are not the same

Two nulls count as different, so many rows can have no value in a unique column. If you want at most one,
write `UNIQUE NULLS NOT DISTINCT`, available from Postgres 15. For that rule, remove
the `WHERE` line above so the query also counts repeated nulls.

## While your app is running

Between the build and the end of the migration, your app can already meet the new rule. A unique index
refuses a second equal value before the build is even finished. So handle that error in the app first.

## Did the index become a constraint?

```sql
SELECT conindid::regclass
         AS backing_index
FROM pg_constraint
WHERE conrelid =
      'orders'::regclass
  AND contype = 'u'
  AND conname =
      'orders_reference_key';
```

After step 2, look for one row naming `orders_reference_key`.
If there is no row, a working unique index may still reject duplicates.
Check that the index is valid before retrying just the attachment.

## Find out before you merge

Duplicates are the reason that this migration fails in production and nowhere else. Antifailure keeps
equal values equal when it [masks your data](/docs/concepts/masking), so the copy has the same duplicates,
and the migration fails on the pull request.
