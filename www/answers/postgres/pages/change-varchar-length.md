---
title: Change varchar length in Postgres, and when it locks the table
description: Widening varchar or changing it to text avoids a rewrite. Making it shorter rewrites the table and blocks reads. Measured on Postgres 15 to 19.
change: Change the length of a varchar
compare: varchar-longer, varchar-shorter
related: change-integer-to-bigint, add-check-constraint, change-timestamp-to-timestamptz
---
**Widening a `varchar` takes a lock but skips the rewrite. Shrinking it rewrites the table.** On 10
million rows, `varchar(50)` to `varchar(100)` took {{took varchar-longer}}. `varchar(50)` to `varchar(20)`
took {{took varchar-shorter}}, and nobody could read the table in that time.

{{chart varchar-longer varchar-shorter}}

## What we measured

{{measured varchar-longer varchar-text varchar-shorter varchar-shorter-check}}

## Longer, or no limit at all

{{sql varchar-longer}}

{{sql varchar-text}}

Postgres stores `varchar(50)`, `varchar(100)` and `text` in the same way. Only the limit differs, and the
limit is in the catalog. A value that fitted before still fits, so no row has to be read.

An index on the column is kept too. We checked the files of the table before and after: they were the same.

## Shorter

{{sql varchar-shorter}}

{{lock varchar-shorter}}

Now a value could be too long. Postgres does not only check the rows, it writes all of them again, even
when every value fits. You need room on the disk for a second copy.

## Limit new values without rewriting old rows

Leave the type as it is and limit the length with a rule. Commit the first step before validation
so the scan does not hold the first step's exclusive lock:

{{steps varchar-shorter-check}}

The rule counts characters, including trailing spaces. A shorter `varchar` can trim extra spaces instead.
You can change the limit later without a rewrite by adding the new rule and dropping the old one.

## Will a 20-character limit work?

```sql
SELECT id,
       length(status)
         AS characters
FROM orders
WHERE length(status) > 20
LIMIT 10;
```

Expect no rows before validation. A 21-character status breaks the rule even if its last character
is a space. Check what the app writes before shortening any stored values.

## If a value does not fit

{{refused varchar-too-long}}

For this tighter limit of five, Postgres stops with SQLSTATE `{{code varchar-too-long}}`. The message does not
say which row. Find them:

```sql
SELECT id, length(status) FROM orders WHERE length(status) > 5 LIMIT 20;
```

`USING left(status, 5)` cuts them off if that is what you want. What is cut off is gone.

## Even the fast one can block

The change needs the table to itself for a moment. When a long query is running, it waits, and all later
queries wait behind it. Run `SET lock_timeout = '3s';` first, and try again if it gives up.

## Find out before you merge

The longest value in your production data decides whether the shorter type works, and a test database does
not have it. Antifailure runs the migration on [a masked copy](/docs/concepts/masking) of that data and
reports a [table that is written again](/docs/concepts/insights) before you merge.
