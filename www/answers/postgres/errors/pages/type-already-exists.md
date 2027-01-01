---
title: type "order_status" already exists
description: CREATE TYPE has no IF NOT EXISTS, and dropping a table leaves its enum behind. How to write the migration so that it can run twice.
message: type "%s" already exists
kind: migration
related: relation-already-exists, enum-label-already-exists, cannot-drop-because-other-objects-depend-on-it
---
**A type with this name is in the schema already. `CREATE TYPE` has no `IF NOT EXISTS`, so catch the error in a `DO`
block or drop the old type first.** The usual reason is a table that was dropped while its enum stayed behind.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status);
```

A rollback of the migration removes the table and forgets the type:

```sql works
DROP TABLE orders;
```

```sql fails
CREATE TYPE order_status AS ENUM ('open', 'paid', 'refunded');
```

## Look at the old one

```sql works
SELECT enum_range(NULL::order_status);
```

It lacks `refunded`. Skipping the step would leave you with a type that refuses the new value.

## No table uses it

Then drop it and make it again. Without `CASCADE` this is safe, because Postgres refuses while a column uses the type:

```sql works
DROP TYPE order_status;
CREATE TYPE order_status AS ENUM ('open', 'paid', 'refunded');
```

Add the same `DROP TYPE` to the part of the migration that undoes it.

## A table uses it

Keep the type and only add what is missing:

```sql works
DO $$
BEGIN
  CREATE TYPE order_status AS ENUM ('open', 'paid', 'refunded');
EXCEPTION WHEN duplicate_object THEN
  RAISE NOTICE 'order_status is there already';
END $$;
ALTER TYPE order_status ADD VALUE IF NOT EXISTS 'refunded';
```

## The same message for a table

Each table also makes a type with its own name. So a new table cannot be called like an enum:

```sql fails
CREATE TABLE order_status (id integer, label text);
```

The hint says it. This happens when you replace an enum by a table. Give the table another name, such as the plural:

```sql works
CREATE TABLE order_statuses (id integer PRIMARY KEY, label text);
```
