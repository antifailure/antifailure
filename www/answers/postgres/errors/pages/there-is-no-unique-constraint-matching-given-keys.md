---
title: there is no unique constraint matching given keys for referenced table "users"
description: A foreign key has to point at columns that are unique together. How to find out what the other table lacks, and which index does not count.
message: there is no unique constraint matching given keys for referenced table "%s" | there is no primary key for referenced table "%s"
kind: migration
related: foreign-key-constraint-cannot-be-implemented, number-of-referencing-and-referenced-columns-disagree, cannot-use-a-deferrable-unique-constraint
---
**The column that your foreign key points at is not unique, so Postgres cannot say which row is meant.** The table to
repair is the other one, the one named in the message. Make the column its primary key or give it a `UNIQUE` constraint.

```sql setup
CREATE TABLE users_import (id integer, email text, deleted boolean);
INSERT INTO users_import VALUES (1, 'ada@example.com', false), (2, 'grace@example.com', false);
CREATE TABLE users AS SELECT * FROM users_import;
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer, email text);
```

`CREATE TABLE AS` copies the rows and nothing else, so `users` has no primary key:

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (user_id) REFERENCES users (id);
```

If you leave the column out, Postgres looks for the primary key and says so:

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (user_id) REFERENCES users;
```

```sql works
ALTER TABLE users ADD PRIMARY KEY (id);
ALTER TABLE orders ADD FOREIGN KEY (user_id) REFERENCES users (id);
```

After a restore, this message often means that the primary key was not restored, for example because of a double row. Look
for an earlier error in the log.

## A unique index with a WHERE does not count

```sql setup
CREATE UNIQUE INDEX users_email_active ON users (email) WHERE NOT deleted;
```

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (email) REFERENCES users (email);
```

It lets two deleted users have the same address, so the address does not name one row. The same is true for an index on
`lower(email)`. A plain unique index on the column is enough, also when it is not a constraint:

```sql works
CREATE UNIQUE INDEX users_email_all ON users (email);
ALTER TABLE orders ADD FOREIGN KEY (email) REFERENCES users (email);
```

## Two columns that are unique together

If the other table is unique on `(shop_id, number)`, then `number` alone is not unique:

```sql setup
CREATE TABLE invoices (shop_id integer, number integer, PRIMARY KEY (shop_id, number));
```

```sql fails
CREATE TABLE payments (id integer PRIMARY KEY, invoice integer REFERENCES invoices (number));
```

Point at both:

```sql works
CREATE TABLE payments (
  id      integer PRIMARY KEY,
  shop_id integer,
  invoice integer,
  FOREIGN KEY (shop_id, invoice) REFERENCES invoices (shop_id, number)
);
```

A foreign key locks both tables when you add it. [We measured how to keep that short](/answers/postgres/add-foreign-key).
