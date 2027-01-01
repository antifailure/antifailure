---
title: argument of WHERE must be type boolean, not type integer
description: Postgres does not take a number or a text for true or false. Write a comparison. Also an UPDATE with AND between two columns gives this error.
message: argument of %s must be type %s, not type %s
kind: query
related: operator-does-not-exist, multiple-assignments-to-same-column, column-is-of-type-but-expression-is-of-type
---
**A condition has to be true or false, and Postgres does not count a number such as `1` as true.** Write what you compare, for
example `active = 1` or `stock > 0`. If the message says `AND` and comes from an `UPDATE`, you need a comma there.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, active integer, stock integer, price integer);
INSERT INTO products VALUES (1, 'Lamp', 1, 5, 40), (2, 'Chair', 0, 0, 90);
```

```sql fails
SELECT name FROM products WHERE active;
```

```sql works
SELECT name FROM products WHERE active = 1;
```

MySQL has no real type for true and false and uses numbers, so this comes with tables from there. The better fix is to change
the column once:

```sql works
ALTER TABLE products ALTER COLUMN active TYPE boolean USING active <> 0;
SELECT name FROM products WHERE active;
```

After this, `active = 1` fails with another message, because now there is a number on the wrong side. So change the app at the
same time. If the column has a default such as `1`, drop the default before and set it to `true` after, or the change is refused. On a big
table this statement writes every row again, and nobody can use the table until it is done.

## AND in an UPDATE

```sql fails
UPDATE products SET stock = 3 AND price = 35 WHERE id = 1;
```

Postgres reads this as one value for `stock`: the result of `3 AND price = 35`. Between two columns belongs a comma:

```sql works
UPDATE products SET stock = 3, price = 35 WHERE id = 1 RETURNING *;
```

MySQL runs the first form without an error and writes 0 or 1 into the column. If an old app has such a line, its data may be
wrong already.

## NOT, OR and CASE

All of them follow the same rule. `NOT stock` is often meant as "nothing in stock":

```sql fails
SELECT name, CASE WHEN NOT stock THEN 'sold out' ELSE 'here' END FROM products;
```

```sql works
SELECT name, CASE WHEN stock = 0 THEN 'sold out' ELSE 'here' END FROM products ORDER BY id;
```

## LIMIT must be type bigint

The same message with `LIMIT` in it means that the number of rows arrived as a text:

```sql fails
SELECT name FROM products LIMIT '1'::text;
```

Turn it into a number in the app, or write `LIMIT $1::text::bigint`.
