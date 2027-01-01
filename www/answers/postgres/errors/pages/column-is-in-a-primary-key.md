---
title: column "country" is in a primary key
description: You cannot DROP NOT NULL on a column of the primary key. What to do when one part of the key may be empty.
message: column "%s" is in a primary key
kind: migration
related: multiple-primary-keys-are-not-allowed, contains-null-values
---
**No column of a primary key can be empty, so `DROP NOT NULL` is refused.** If this column really may have no value, it cannot be
a part of the key. Give the table another key and protect the old columns with `UNIQUE`.

```sql setup
CREATE TABLE tax_rates (product text, country text, rate integer, PRIMARY KEY (product, country));
INSERT INTO tax_rates VALUES ('book', 'DE', 7), ('book', 'FR', 5);
```

You want one row without a country, as the rate for all others:

```sql fails
ALTER TABLE tax_rates ALTER COLUMN country DROP NOT NULL;
```

## Give the table another key

```sql works
ALTER TABLE tax_rates DROP CONSTRAINT tax_rates_pkey;
ALTER TABLE tax_rates ADD COLUMN id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY;
```

If a foreign key of another table uses the old key, the first statement is refused until that foreign key is gone. On a big table, the
second one writes every row again, and nobody can use the table until it is done.

The key is gone, but the two columns still have to be filled:

```sql works
SELECT attname, attnotnull FROM pg_attribute
WHERE attrelid = 'tax_rates'::regclass AND attname IN ('product', 'country') ORDER BY attname;
```

So the first statement is needed after all, and now it is allowed:

```sql works
ALTER TABLE tax_rates ALTER COLUMN country DROP NOT NULL;
```

## Keep the rule that the key gave you

A plain `UNIQUE` treats two empty values as different, so you could store the rate for all others twice. `NULLS NOT
DISTINCT` closes that gap. It exists from Postgres 15 on:

```sql works
ALTER TABLE tax_rates ADD UNIQUE NULLS NOT DISTINCT (product, country);
INSERT INTO tax_rates (product, country, rate) VALUES ('book', NULL, 20);
INSERT INTO tax_rates (product, country, rate) VALUES ('book', NULL, 19)
ON CONFLICT (product, country) DO UPDATE SET rate = excluded.rate;
SELECT product, country, rate FROM tax_rates ORDER BY id;
```

## Or keep the key

A word such as `'any'` in the column needs no change to the table at all. It is simple, but each query has to know the
word, and a foreign key to a table of countries would refuse it.
