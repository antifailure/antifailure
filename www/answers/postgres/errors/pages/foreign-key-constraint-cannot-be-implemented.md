---
title: foreign key constraint "orders_user_id_fkey" cannot be implemented
description: The two columns of the foreign key have types that Postgres cannot compare, such as text and uuid. Which one to change and how.
message: foreign key constraint "%s" cannot be implemented
kind: migration
related: there-is-no-unique-constraint-matching-given-keys, column-cannot-be-cast-automatically-to-type
---
**The two columns have different types, and Postgres cannot compare them. `DETAIL` names both.** Give the column in the new
table the type of the column that it points at.

```sql setup
CREATE TABLE users (id uuid PRIMARY KEY, name text);
INSERT INTO users VALUES ('11111111-1111-4111-8111-111111111111', 'Ada');
CREATE TABLE orders (id integer PRIMARY KEY, user_id text);
INSERT INTO orders VALUES (1, '11111111-1111-4111-8111-111111111111'), (2, 'guest');
```

```sql fails
ALTER TABLE orders ADD CONSTRAINT orders_user_id_fkey FOREIGN KEY (user_id) REFERENCES users (id);
```

The values look the same on your screen. For Postgres one is a text and the other a `uuid`.

## Change the type

First look for values that are no `uuid` at all, because they would stop the change:

```sql works
SELECT id, user_id FROM orders WHERE user_id !~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$';
```

Order 2 belongs to no user, so it gets no value:

```sql works
UPDATE orders SET user_id = NULL WHERE user_id = 'guest';
ALTER TABLE orders ALTER COLUMN user_id TYPE uuid USING user_id::uuid;
ALTER TABLE orders ADD CONSTRAINT orders_user_id_fkey FOREIGN KEY (user_id) REFERENCES users (id);
```

## Not every difference is a problem

`integer` and `bigint` can be compared, so this is accepted:

```sql works
CREATE TABLE products (id bigint PRIMARY KEY);
CREATE TABLE prices (product_id integer REFERENCES products);
```

Do not take that as good, though. When `products.id` goes past 2147483647, no price can be stored for it. Use the same type
on both sides.

## How it gets into a migration

The usual story is that `users.id` was moved from numbers to `uuid`, and a later migration was copied from an old one. In
some tools the type of a reference is a setting of its own with an old default. Look at the SQL that the tool makes, not
at the model.
