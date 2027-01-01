---
title: enum label "paid" already exists
description: ALTER TYPE ADD VALUE or RENAME VALUE met a label that the enum has. IF NOT EXISTS helps for one of them, and not for the other.
message: enum label "%s" already exists
kind: migration
related: type-already-exists, cannot-run-inside-a-transaction-block
---
**The enum already has this label. For a migration that may run twice, write `ADD VALUE IF NOT EXISTS`.** If you wanted to
merge two labels into one, a rename cannot do that. Change the rows first.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid', 'payed');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status);
INSERT INTO orders VALUES (1, 'paid'), (2, 'payed');
```

```sql fails
ALTER TYPE order_status ADD VALUE 'paid';
```

```sql works
ALTER TYPE order_status ADD VALUE IF NOT EXISTS 'paid';
```

With `IF NOT EXISTS` you also cannot move a label. If you write `BEFORE 'open'`, Postgres skips the whole statement and
the order stays:

```sql works
ALTER TYPE order_status ADD VALUE IF NOT EXISTS 'paid' BEFORE 'open';
SELECT enum_range(NULL::order_status);
```

## Merge two labels

Here a typing mistake became a label of its own. A rename is refused:

```sql fails
ALTER TYPE order_status RENAME VALUE 'payed' TO 'paid';
```

Repair the rows, and the wrong label is no longer used:

```sql works
UPDATE orders SET status = 'paid' WHERE status = 'payed';
SELECT id, status FROM orders ORDER BY id;
```

The label itself stays in the type, because Postgres has no command to remove one. To get rid of it you need a new type:

```sql works
BEGIN;
ALTER TYPE order_status RENAME TO order_status_old;
CREATE TYPE order_status AS ENUM ('open', 'paid');
ALTER TABLE orders ALTER COLUMN status TYPE order_status USING status::text::order_status;
DROP TYPE order_status_old;
COMMIT;
```

This writes the whole table again and nobody can use it meanwhile. On a big table it is often better to leave the unused
label where it is.

Labels are compared letter by letter. `Paid` and `paid` are two labels, and Postgres does not warn you when you add
the second one.
