---
title: update or delete on table "users" violates foreign key constraint "orders_user_id_fkey" on table "orders"
description: Other rows still point at the row you want to delete. Three ways to decide what happens to them, and what changed in Postgres 18.
message: update or delete on table "%s" violates foreign key constraint "%s" on table "%s" | update or delete on table "%s" violates RESTRICT setting of foreign key constraint "%s" on table "%s"
kind: data
related: insert-or-update-violates-foreign-key-constraint, violates-not-null-constraint
---
**Rows in another table still point at this one, so Postgres does not let it go.** The last table in the message is the one that holds
them. Decide what should happen to those rows: delete them, keep them without the link, or do not delete at all.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer REFERENCES users);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO orders VALUES (10, 1), (11, 1);
```

```sql fails
DELETE FROM users WHERE id = 1;
```

## See who points here

The message only names the first table that is in the way. This lists all of them, with the rule for a delete:

```sql works
SELECT conrelid::regclass AS from_table, conname, pg_get_constraintdef(oid) AS rule
FROM pg_constraint
WHERE confrelid = 'users'::regclass AND contype = 'f';
```

## Decide once, in the table

`ON DELETE SET NULL` keeps the orders and empties the link. `ON DELETE CASCADE` deletes them too:

```sql works
ALTER TABLE orders
  DROP CONSTRAINT orders_user_id_fkey,
  ADD CONSTRAINT orders_user_id_fkey FOREIGN KEY (user_id) REFERENCES users ON DELETE SET NULL;
DELETE FROM users WHERE id = 1;
SELECT * FROM orders ORDER BY id;
```

Adding the constraint again checks all rows, and this statement stops reads and writes on both tables until it is done. On big tables, [do it in two
steps](/answers/postgres/add-foreign-key).

Be slow with `CASCADE`. It follows every link from table to table, and it does not say how much it took along. `DELETE 1` counts
only the row that you named. For things like invoices, the error is the better friend.

## Changing the id

An update of `id` is refused for the same reason. There, `ON UPDATE CASCADE` writes the new number into the other table. Better is
a key that never changes.

## RESTRICT has words of its own now

With `ON DELETE RESTRICT`, Postgres 18 changed both the message and the SQLSTATE. Code that only looks for `23503` misses the new
one:

```sql setup
CREATE TABLE invoices (id integer PRIMARY KEY, user_id integer REFERENCES users ON DELETE RESTRICT);
INSERT INTO invoices VALUES (1, 2);
```

```sql fails
DELETE FROM users WHERE id = 2;
```
