---
title: column "paid" does not exist
description: Often the column is there and the quotes are wrong. Double quotes make a name, single quotes a value. Also capital letters and names from SELECT.
message: column "%s" does not exist | column %s.%s does not exist
kind: query
related: column-of-relation-does-not-exist, zero-length-delimited-identifier, relation-does-not-exist, missing-from-clause-entry-for-table
---
**Postgres looked for a column with this name and found none. If the name in the message is really a value, you used
double quotes where single quotes belong.** If it is a column, look at its capital letters, and at the tables in `FROM`.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text, "createdAt" date, price integer, amount integer);
INSERT INTO orders VALUES (1, 'paid', '2026-01-10', 5, 3), (2, 'open', '2026-02-11', 7, 1);
```

## A value in double quotes

```sql fails
SELECT id FROM orders WHERE status = "paid";
```

```sql works
SELECT id FROM orders WHERE status = 'paid';
```

The same happens when code puts a text into the SQL without any quotes. Use a parameter there.

## Capital letters

Without quotes, Postgres makes all letters small. The column was created as `createdAt`, so only the quoted name fits:

```sql fails
SELECT createdAt FROM orders;
```

```sql works
SELECT "createdAt" FROM orders ORDER BY id;
```

Here the hint is right, and it also finds small typing mistakes. It only compares letters, though. For `"paid"` above
it proposed `orders.id`, which has nothing to do with the problem.

```sql fails
SELECT o.statsu FROM orders o;
```

## A name that you made in SELECT

`WHERE` works on the rows before `SELECT` gives anything a name:

```sql fails
SELECT id, price * amount AS total FROM orders WHERE total > 10;
```

Write the calculation again, or do it one level deeper:

```sql works
SELECT id, total
FROM (SELECT id, price * amount AS total FROM orders) AS sums
WHERE total > 10;
```

`ORDER BY` and `GROUP BY` do know the new name. `HAVING` does not.

## Right after a deploy

If the column is new, the app may have started before the migration ran. If it is old, a migration removed or renamed
it while the old version of the app was still running. Add the new column first, change the app, and remove the old
column one release later.
