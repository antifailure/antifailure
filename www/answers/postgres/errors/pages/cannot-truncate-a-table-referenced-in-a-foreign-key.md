---
title: cannot truncate a table referenced in a foreign key constraint
description: TRUNCATE does not look at rows, so even an empty table with a foreign key stops it. When to name both tables, and what CASCADE empties.
message: cannot truncate a table referenced in a foreign key constraint
kind: data
related: cannot-drop-because-other-objects-depend-on-it, there-is-no-unique-constraint-matching-given-keys
---
**Another table has a foreign key to this one. `TRUNCATE` does not check single rows, so it refuses, even when the other
table is empty.** Name both tables in one statement, or use `DELETE`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer REFERENCES users);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
```

`orders` has no row at all here:

```sql fails
TRUNCATE users;
```

## Empty both

```sql works
TRUNCATE users, orders;
```

Postgres accepts this, because afterwards no order is left that could point to a missing user.

## Think before you use CASCADE

The hint offers it, and it does more than people expect from the word. With a foreign key, `ON DELETE CASCADE` removes the
rows that belong to a deleted row. `TRUNCATE ... CASCADE` empties the whole other table, also the rows that point to
nobody:

```sql setup
INSERT INTO users VALUES (1, 'Ada');
INSERT INTO orders VALUES (10, 1), (11, NULL);
```

```sql works
TRUNCATE users CASCADE;
SELECT count(*) FROM orders;
```

Order 11 had no user and is gone as well. The rule goes on to the tables that point to `orders`, and so on. The notices
name each one, but at that time it has happened. You can still roll back if you are in a transaction.

## Only some rows

`DELETE` checks row by row and only stops for a user who really has an order:

```sql setup
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO orders VALUES (10, 1);
```

```sql works
DELETE FROM users u WHERE NOT EXISTS (SELECT FROM orders o WHERE o.user_id = u.id);
SELECT id, name FROM users;
```

It is slower on a big table, and it does not reset the numbering of `id`. With `TRUNCATE` you have to ask for that too, with
`RESTART IDENTITY`.

## In tests

This message is common in test suites that clean up between two tests. Put all tables into one `TRUNCATE`. Then their order does
not matter, and you do not have to turn the foreign keys off.
