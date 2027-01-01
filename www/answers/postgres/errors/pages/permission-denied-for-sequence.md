---
title: permission denied for sequence orders_id_seq
description: The role may insert into the table but not use the sequence behind a serial id. How to grant it, and why identity columns do not need it.
message: permission denied for sequence %s
kind: access
related: permission-denied-for-table, cannot-change-owner-of-sequence, cannot-add-identity-to-a-column-with-a-default
---
**A `serial` column takes its number from a sequence, and the sequence has rights of its own.** Give the role `USAGE` on the sequence as well as `INSERT` on the table. A column
that is `GENERATED AS IDENTITY` does not need this.

```sql setup
CREATE ROLE app;
CREATE TABLE orders (id serial PRIMARY KEY, total integer);
GRANT SELECT, INSERT ON orders TO app;
SET ROLE app;
```

```sql fails
INSERT INTO orders (total) VALUES (20);
```

```sql works
RESET ROLE;
GRANT USAGE ON SEQUENCE orders_id_seq TO app;
SET ROLE app;
INSERT INTO orders (total) VALUES (20) RETURNING id;
```

## For all tables, now and later

```sql works
RESET ROLE;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE ON SEQUENCES TO app;
```

The second line is for later, but only for sequences that are made by the role that runs it. If your migrations run as another role, name that role:
`ALTER DEFAULT PRIVILEGES FOR ROLE migrator IN SCHEMA public ...`.

Write these next to the lines for the tables. People remember the tables and forget the sequences, and then the first table with a `serial` column
breaks in production.

## Use an identity column

Its sequence is an inner part of the table, and nobody asks for a right on it:

```sql works
CREATE TABLE invoices (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, total integer);
REVOKE ALL ON SEQUENCE invoices_id_seq FROM app;
GRANT INSERT ON invoices TO app;
SET ROLE app;
INSERT INTO invoices (total) VALUES (35);
```

## When USAGE is not enough

`USAGE` is for `nextval` and `currval`. To set the sequence, a role needs `UPDATE`, which you should keep for administrators:

```sql fails
SELECT setval('orders_id_seq', 100);
```

If a script that puts sequences right runs as the app, let it run as the owner of the tables instead:

```sql works
RESET ROLE;
SELECT setval('orders_id_seq', 100);
```
