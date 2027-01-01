---
title: default for column "status" cannot be cast automatically to type order_status
description: The values can be converted, but the default of the column cannot. Drop the default, change the type and set it again in one statement.
message: default for column "%s" cannot be cast automatically to type %s
kind: migration
related: column-cannot-be-cast-automatically-to-type, type-already-exists
---
**`USING` converts the rows, but not the default of the column. Take the default away, change the type and set the default
again.** All three fit into one `ALTER TABLE`, so no row is ever added without a default.
Postgres writes the whole table again for the new type, and nobody can read or write it during that time.

This is what you meet when you turn a text column into an enum:

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid');
CREATE TABLE orders (id integer PRIMARY KEY, status text NOT NULL DEFAULT 'open');
INSERT INTO orders VALUES (1, 'paid'), (2, DEFAULT);
```

```sql fails
ALTER TABLE orders ALTER COLUMN status TYPE order_status USING status::order_status;
```

The rows are fine. The message only speaks of the default, which is stored as the expression `'open'::text`:

```sql works
SELECT pg_get_expr(adbin, adrelid) AS default_value
FROM pg_attrdef WHERE adrelid = 'orders'::regclass;
```

## Do all three together

```sql works
ALTER TABLE orders
  ALTER COLUMN status DROP DEFAULT,
  ALTER COLUMN status TYPE order_status USING status::order_status,
  ALTER COLUMN status SET DEFAULT 'open';
```

```sql works
INSERT INTO orders (id) VALUES (3);
SELECT id, status FROM orders ORDER BY id;
```

If you split this over three migrations, an insert between the first and the last fails, because `status` is `NOT NULL`.
Without `NOT NULL` it would be worse: the row is stored with no status, and nobody hears about it.

## When a tool writes the migration

Many tools compare your model with the table and write only the line with the new type. They do not know that the
default is in the way. Add the other two lines by hand, and also to the part that goes back:

```sql works
ALTER TABLE orders
  ALTER COLUMN status DROP DEFAULT,
  ALTER COLUMN status TYPE text,
  ALTER COLUMN status SET DEFAULT 'open';
```
