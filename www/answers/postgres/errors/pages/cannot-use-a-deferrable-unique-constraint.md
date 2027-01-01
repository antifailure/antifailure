---
title: cannot use a deferrable unique constraint for referenced table "products"
description: A foreign key cannot point at a rule that is only checked at the end of a transaction. Add a second unique rule or make this one immediate.
message: cannot use a deferrable unique constraint for referenced table "%s" | cannot use a deferrable primary key for referenced table "%s"
kind: migration
related: there-is-no-unique-constraint-matching-given-keys, constraint-is-not-deferrable
---
**The `UNIQUE` or primary key that you point at is `DEFERRABLE`, so for a moment two rows may have the same value.** A foreign
key needs a rule that always holds. Add a second one that is not deferrable, or replace the old one.

```sql setup
CREATE TABLE products (
  id       integer PRIMARY KEY,
  position integer UNIQUE DEFERRABLE INITIALLY IMMEDIATE
);
INSERT INTO products VALUES (1, 1), (2, 2);
```

```sql fails
CREATE TABLE labels (id integer PRIMARY KEY, position integer REFERENCES products (position));
```

A deferrable rule is there for a reason, usually to swap two values in one statement:

```sql works
UPDATE products SET position = 3 - position;
```

So look for who needs it before you change it. The better question is often whether the foreign key should point at that
column at all. A position is something that moves. The `id` does not:

```sql works
CREATE TABLE labels (id integer PRIMARY KEY, product_id integer REFERENCES products (id));
```

## If it is the right column

Then the rule has to go and come back without `DEFERRABLE`. This builds the index again, and nobody can use the table until it is done:

```sql works
ALTER TABLE products
  DROP CONSTRAINT products_position_key,
  ADD CONSTRAINT products_position_key UNIQUE (position);
```

`ALTER CONSTRAINT` looks like a shorter way, but it can only change `DEFERRABLE` for foreign keys.

## The same for a primary key

```sql setup
CREATE TABLE stores (id integer PRIMARY KEY DEFERRABLE);
```

```sql fails
CREATE TABLE visits (store_id integer REFERENCES stores);
```

```sql works
ALTER TABLE stores DROP CONSTRAINT stores_pkey, ADD PRIMARY KEY (id);
CREATE TABLE visits (store_id integer REFERENCES stores);
```

`INSERT ... ON CONFLICT` cannot use a deferrable rule either. That is one more reason to use them only where you swap
values.
