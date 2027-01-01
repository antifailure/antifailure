---
title: DEFAULT is not allowed in this context
description: DEFAULT can only stand alone as a value in INSERT or UPDATE, not inside coalesce, CASE or SELECT. How to use the default when a value is missing.
message: DEFAULT is not allowed in this context
kind: query
related: values-lists-must-all-be-the-same-length, violates-not-null-constraint, cannot-insert-a-non-default-value
---
**`DEFAULT` is not a value that you can calculate with. It may only stand alone in `VALUES` or after `SET ... =`.** Inside of
`coalesce`, `CASE` or a `SELECT`, write the default itself, or leave out the column.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text NOT NULL DEFAULT 'open', note text);
```

## "Use the default if the value is missing"

This is what most people want when they get here:

```sql fails
PREPARE add_order AS INSERT INTO orders (id, status) VALUES ($1, coalesce($2, DEFAULT));
```

There is no way to say this in one expression. If the app can tell that the value is missing, let it send another statement:

```sql works
INSERT INTO orders (id, status) VALUES (1, DEFAULT);
INSERT INTO orders (id) VALUES (2);
SELECT id, status FROM orders ORDER BY id;
```

If it cannot, repeat the value of the default in the query. Then there are two places to change one day:

```sql works
PREPARE add_order AS INSERT INTO orders (id, status) VALUES ($1, coalesce($2, 'open'));
EXECUTE add_order (3, NULL);
```

## Let the table do it

A trigger can replace a `NULL`, so that all apps get the same result:

```sql works
CREATE FUNCTION fill_status() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  new.status := coalesce(new.status, 'open');
  RETURN new;
END $$;
CREATE TRIGGER fill_status BEFORE INSERT ON orders FOR EACH ROW EXECUTE FUNCTION fill_status();
INSERT INTO orders (id, status) VALUES (4, NULL) RETURNING id, status;
```

It runs before the `NOT NULL` rule is checked, so this works.

## In INSERT with SELECT

```sql fails
INSERT INTO orders (id, status) SELECT 5, DEFAULT;
```

A `SELECT` is a query of its own and does not know the table that you insert into. Take the column out of the list instead:

```sql works
INSERT INTO orders (id) SELECT 5 RETURNING id, status;
```
