---
title: column "settings" is of type jsonb but expression is of type text
description: The value has another type than the column, and Postgres does not convert it here. Where to put the cast, and why it works by hand and not in the app.
message: column "%s" is of type %s but expression is of type %s
kind: query
related: operator-does-not-exist, insert-has-more-expressions-than-target-columns, argument-of-where-must-be-type-boolean
---
**The value that you write has another type than the column, and Postgres does not convert between the two by itself.** Add
a cast to the value, for example `$1::jsonb`. If the types look mixed up, check the order of the columns first.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status, settings jsonb, due date);
```

## In the app, but not by hand

This works, because a text in quotes takes the type of the column:

```sql works
INSERT INTO orders VALUES (1, 'open', '{"gift": true}', '2026-01-10');
```

A driver may say that its value is a text. Then it has a type, and it is the wrong one:

```sql fails
PREPARE set_status (text) AS UPDATE orders SET status = $1 WHERE id = 1;
```

```sql fails
PREPARE set_settings (text) AS UPDATE orders SET settings = $1 WHERE id = 1;
```

```sql works
PREPARE set_both (text, text) AS UPDATE orders SET status = $1::order_status, settings = $2::jsonb WHERE id = 1;
EXECUTE set_both ('paid', '{"gift": false}');
SELECT * FROM orders;
```

With JDBC, `stringtype=unspecified` in the connection address has the same effect for all statements. An ORM has a type
for enum and JSON columns, and that is the better place.

## The columns are in another order

```sql fails
INSERT INTO orders (id, due, status) VALUES (2, 'open'::order_status, date '2026-02-11');
```

No cast helps here. The two values have changed places.

## Inside a CASE

A text in quotes is only free to change while it stands alone. The result of a `CASE` has a type of its own, and if all its
branches are plain texts, that type is `text`:

```sql fails
UPDATE orders SET due = CASE WHEN id = 1 THEN '2026-03-12' END;
```

```sql works
UPDATE orders SET due = CASE WHEN id = 1 THEN date '2026-03-12' END;
SELECT id, due FROM orders;
```
