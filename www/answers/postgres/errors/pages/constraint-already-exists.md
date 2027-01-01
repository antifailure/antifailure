---
title: constraint "price_positive" for relation "products" already exists
description: The table has a rule with this name, and ADD CONSTRAINT has no IF NOT EXISTS. Two ways to write a migration that can run twice.
message: constraint "%s" for relation "%s" already exists
kind: migration
related: constraint-does-not-exist, relation-already-exists, check-constraint-is-violated-by-some-row
---
**The table already has a constraint with this name, and `ADD CONSTRAINT` knows no `IF NOT EXISTS`.** Compare the rule
that is there with the one you want. If they are the same, skip the step. If not, replace the old one.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, price integer, CONSTRAINT price_positive CHECK (price >= 0));
INSERT INTO products VALUES (1, 250);
```

```sql fails
ALTER TABLE products ADD CONSTRAINT price_positive CHECK (price > 0);
```

## Compare the two

```sql works
SELECT conname, pg_get_constraintdef(oid) AS rule, convalidated
FROM pg_constraint
WHERE conrelid = 'products'::regclass AND conname = 'price_positive';
```

The old rule allows a price of 0 and the new one does not. If you had only looked at the name, you would have skipped
the step and kept the wrong rule. `convalidated` is `f` when the rule was added with `NOT VALID` and never checked.

## Replace it

Do both in one statement. Then there is no moment without a rule:

```sql works
ALTER TABLE products
  DROP CONSTRAINT IF EXISTS price_positive,
  ADD CONSTRAINT price_positive CHECK (price > 0);
```

This can run as often as you like. Postgres reads the whole table each time, so on a big one use
[NOT VALID and VALIDATE](/answers/postgres/add-check-constraint).

## Or add it only when it is missing

```sql works
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_constraint
    WHERE conrelid = 'products'::regclass AND conname = 'price_positive'
  ) THEN
    ALTER TABLE products ADD CONSTRAINT price_positive CHECK (price > 0);
  END IF;
END $$;
```

Do not leave out the line with `conrelid`. The name of a `CHECK` only has to be free in its own table, so another
table may have the same one:

```sql works
CREATE TABLE offers (price integer, CONSTRAINT price_positive CHECK (price > 0));
```

`UNIQUE` and `PRIMARY KEY` are different. They make an index with the same name, and the name of an index has to be free in the
whole schema. There you get [relation already exists](/answers/postgres/errors/relation-already-exists).
