---
title: cannot drop table users because other objects depend on it
description: A view, a foreign key or a column still uses what you want to drop. Why CASCADE can remove more than you think, and what to do instead.
message: cannot drop %s because other objects depend on it | cannot drop desired object(s) because other objects depend on them
kind: migration
related: cannot-drop-because-it-is-required, cannot-truncate-a-table-referenced-in-a-foreign-key, role-cannot-be-dropped-because-some-objects-depend-on-it
---
**Something else uses the thing you want to drop, so Postgres kept it. `DETAIL` lists what.** Remove or change those
things yourself, one by one. `CASCADE` does it for you, but it also removes things that you may still need.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text, country text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer REFERENCES users, total integer);
CREATE VIEW german_users AS SELECT id, email FROM users WHERE country = 'DE';
CREATE VIEW german_emails AS SELECT email FROM german_users;
INSERT INTO users VALUES (1, 'ada@example.com', 'DE');
INSERT INTO orders VALUES (1, 1, 20);
```

```sql fails
DROP TABLE users;
```

A column can be in the same position:

```sql fails
ALTER TABLE users DROP COLUMN country;
```

`german_emails` is listed too, although it does not use `users` itself. It uses the first view.

## What CASCADE would do

Try it in a transaction and look at the notice. Then take it back:

```sql works
BEGIN;
DROP TABLE users CASCADE;
SELECT id, user_id FROM orders;
ROLLBACK;
```

The views are gone completely. The table `orders` keeps its rows, but it loses the foreign key. From then on anybody can
store an order for a user who does not exist, and nothing says so. While the transaction is open, the tables are
locked, so do this on a copy and not in production.

## Do it step by step

Remove what depends on the column first, then drop the column. If the app still needs `german_emails`, create it again
in the same transaction, from a column that stays:

```sql works
BEGIN;
DROP VIEW german_emails;
DROP VIEW german_users;
ALTER TABLE users ADD COLUMN country_code char(2);
UPDATE users SET country_code = country;
ALTER TABLE users DROP COLUMN country;
CREATE VIEW german_emails AS SELECT email FROM users WHERE country_code = 'DE';
COMMIT;
```

For the table, decide about the foreign key on purpose:

```sql works
DROP VIEW german_emails;
ALTER TABLE orders DROP CONSTRAINT orders_user_id_fkey;
DROP TABLE users;
```

## Several things at once

If you drop more than one thing, the message is a little different, because Postgres does not know which one to name:

```sql setup
CREATE TABLE products (id integer PRIMARY KEY);
CREATE TABLE prices (product_id integer);
CREATE VIEW product_ids AS SELECT id FROM products;
```

```sql fails
DROP TABLE products, prices;
```

`DETAIL` says which of the two is the problem. `DROP TABLE` takes only tables, so the view needs a statement of its
own. Foreign keys between tables in one list are no problem, in any order.

```sql works
DROP VIEW product_ids;
DROP TABLE products, prices;
```
