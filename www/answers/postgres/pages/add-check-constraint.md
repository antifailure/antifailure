---
title: Add a CHECK constraint in Postgres without locking the table
description: ADD CONSTRAINT CHECK reads every row while the table is locked. NOT VALID and VALIDATE avoid that, but not in one transaction. Measured on 10 million rows.
change: Add a CHECK constraint
compare: check-direct, check-not-valid
related: set-not-null, add-foreign-key, change-varchar-length
---
**A plain `ADD CONSTRAINT ... CHECK` stops reads and writes until every row is checked.** On 10 million
rows that was {{read check-direct}}. Add it with `NOT VALID`, validate it in a second transaction, and
nobody waits.

{{chart check-direct check-not-valid check-one-transaction}}

## What we measured

{{measured check-direct check-not-valid check-one-transaction}}

## The mistake that undoes it

Look at the last line of the table. It has the two safe steps, but in one transaction, and reads waited
{{read check-one-transaction}} again:

{{sql check-one-transaction}}

Postgres keeps every lock until the transaction ends. The first statement takes the strongest lock for a
moment, and `COMMIT` is what gives it back. When the check runs before the `COMMIT`, it runs under that
strong lock.

Many migration tools wrap a file in one transaction. If both statements are in the same file, you have
written the safe version and you run the slow one. Put them in two files.

## The two steps

{{steps check-not-valid}}

From step 1 on, new and changed rows have to follow the rule. If your app still writes values that break
it, those writes fail now, so change the app first.

A change to an old row is checked as well, even when you change another column. A row that breaks the rule
cannot be updated until you repair it.

## If a row breaks the rule

{{refused check-violated}}

The SQLSTATE is `{{code check-violated}}`. Turn the rule around to find the rows:

```sql
SELECT id, quantity FROM orders WHERE NOT (quantity > 0);
```

An empty value passes. `CHECK (quantity > 0)` is not true for a null, but it is not false either, and
Postgres only refuses false. Add [`NOT NULL`](/answers/postgres/set-not-null) if you want both.

## Change a rule that is there

There is no statement that changes the condition of a `CHECK`. Add the new rule under a new name with
`NOT VALID`, validate it, and then drop the old one. The table is protected the whole time.

## Find out before you merge

The one transaction mistake is hard to see in a review, because both statements look right. Antifailure
runs the migration as your tool runs it, on a masked copy of your data, and
[measures the lock that was really held](/docs/concepts/insights).
