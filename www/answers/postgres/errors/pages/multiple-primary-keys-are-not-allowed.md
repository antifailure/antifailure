---
title: multiple primary keys for table "orders" are not allowed
description: A table has one primary key at most. Use one key over two columns, or replace the old key without losing the foreign keys to it.
message: multiple primary keys for table "%s" are not allowed
kind: migration
related: column-is-in-a-primary-key, there-is-no-unique-constraint-matching-given-keys, cannot-drop-because-other-objects-depend-on-it
---
**The table has a primary key already, and it can have only one.** If the key should have two columns, write it once
with both. If you want another key, drop the old one first or use `UNIQUE` for the new one.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, sku text);
CREATE TABLE prices (product_id integer REFERENCES products, amount integer);
```

```sql fails
ALTER TABLE products ADD PRIMARY KEY (sku);
```

## The second rule is only a rule

If `sku` should be required and unique, you do not need a primary key for that. This does the same for the data:

```sql works
ALTER TABLE products
  ALTER COLUMN sku SET NOT NULL,
  ADD CONSTRAINT products_sku_key UNIQUE (sku);
```

Other tables can point at `sku` as well now.

## One key of two columns

Writing the words behind two columns does not make one key:

```sql fails
CREATE TABLE order_lines (
  order_id integer PRIMARY KEY,
  line     integer PRIMARY KEY
);
```

```sql works
CREATE TABLE order_lines (
  order_id integer,
  line     integer,
  PRIMARY KEY (order_id, line)
);
```

## Replace the key

You can drop the old key and add the new one in the same statement. But foreign keys of other tables use the old one, so
here `CASCADE` would remove the link from `prices`. Keep the link by giving the old column a `UNIQUE` first and
moving the foreign key over:

```sql works
BEGIN;
ALTER TABLE products ADD CONSTRAINT products_id_key UNIQUE (id);
ALTER TABLE prices DROP CONSTRAINT prices_product_id_fkey;
ALTER TABLE products DROP CONSTRAINT products_pkey, ADD PRIMARY KEY (sku);
ALTER TABLE prices ADD FOREIGN KEY (product_id) REFERENCES products (id);
COMMIT;
```

All of this looks at every row while it holds locks. Try it on a copy of the real size first.
