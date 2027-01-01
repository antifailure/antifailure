---
title: cannot use column reference in DEFAULT expression
description: A default cannot look at the other columns of the row. Use a generated column if it should always follow them, or a trigger if it is only a start value.
message: cannot use column reference in DEFAULT expression
kind: migration
related: cannot-use-subquery-in-check-constraint, cannot-insert-a-non-default-value, both-default-and-identity-specified
---
**A default is worked out before the row is there, so it cannot use another column.** If the value should always follow the other column, make a generated
column. If it is only a first value that can change later, use a trigger.

```sql fails
CREATE TABLE products (id integer, name text, label text DEFAULT upper(name));
```

## It should always follow

```sql works
CREATE TABLE products (
  id    integer PRIMARY KEY,
  name  text,
  label text GENERATED ALWAYS AS (upper(name)) STORED
);
INSERT INTO products (id, name) VALUES (1, 'lamp');
UPDATE products SET name = 'big lamp' WHERE id = 1;
SELECT * FROM products;
```

`label` changed along with `name`, and nobody can write it directly.

## It is only a start value

```sql works
CREATE TABLE users (id integer PRIMARY KEY, email text, display_name text);
CREATE FUNCTION first_name_guess() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  new.display_name := coalesce(new.display_name, split_part(new.email, '@', 1));
  RETURN new;
END $$;
CREATE TRIGGER first_name_guess BEFORE INSERT ON users FOR EACH ROW EXECUTE FUNCTION first_name_guess();
INSERT INTO users VALUES (1, 'ada@example.com', NULL), (2, 'grace@example.com', 'Grace H.') RETURNING *;
```

## A word without quotes

Very often no column was meant at all. The default is a text, and the quotes are missing:

```sql fails
CREATE TABLE orders (id integer, status text DEFAULT open);
```

```sql works
CREATE TABLE orders (id integer, status text DEFAULT 'open');
```

Double quotes give the same error, since they make a name out of the word. This is common with SQL that was written for MySQL or SQLite.

## Functions without other columns are fine

`now()`, `gen_random_uuid()` or `current_user` may stand in a default. They do not need the row. `now()` gives the start of the transaction, so all rows of
one transaction get the same time.
