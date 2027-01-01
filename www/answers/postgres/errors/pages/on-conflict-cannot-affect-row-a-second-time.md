---
title: ON CONFLICT DO UPDATE command cannot affect row a second time
description: One statement has two new rows with the same key. Which one should win is not clear, so Postgres stops. How to keep one, or add them up.
message: %s command cannot affect row a second time
kind: data
related: duplicate-key-value-violates-unique-constraint, on-conflict-does-not-support-deferrable-constraints
---
**The list that you send contains the same key twice.** The table is not the problem. Postgres would have to insert the first row and then
change it with the second one, and it does not do that in one statement. Remove the duplicates from the list.

```sql setup
CREATE TABLE prices (sku text PRIMARY KEY, price integer);
CREATE TABLE incoming (line integer, sku text, price integer);
INSERT INTO incoming VALUES (1, 'pen', 100), (2, 'ink', 500), (3, 'pen', 120);
```

```sql fails
INSERT INTO prices SELECT sku, price FROM incoming
ON CONFLICT (sku) DO UPDATE SET price = excluded.price;
```

The hint does not say which key it was:

```sql works
SELECT sku, count(*), array_agg(price ORDER BY line) FROM incoming GROUP BY sku HAVING count(*) > 1;
```

## The last one wins

`DISTINCT ON` keeps the first row for each `sku`, so sort the newest to the top:

```sql works
INSERT INTO prices SELECT DISTINCT ON (sku) sku, price FROM incoming ORDER BY sku, line DESC
ON CONFLICT (sku) DO UPDATE SET price = excluded.price;
SELECT * FROM prices ORDER BY sku;
```

If the rows are amounts and not states, add them up with `sum` and `GROUP BY`.

## In an app that sends lists

This error comes and goes, because it needs two equal keys in the same bundle. Sending one row at a time makes it disappear, but it
is slow. Put the rows into a map by key before you send them. Remember what counts as equal: if the index is on `lower(email)`, the
map needs small letters too.

`DO NOTHING` does not have the problem. The second row is just left out:

```sql works
INSERT INTO prices VALUES ('cap', 1), ('cap', 2) ON CONFLICT DO NOTHING;
SELECT * FROM prices WHERE sku = 'cap';
```

## MERGE

It has the same rule and the same message with its own name in front:

```sql fails
MERGE INTO prices p USING incoming i ON p.sku = i.sku
WHEN MATCHED THEN UPDATE SET price = i.price;
```
