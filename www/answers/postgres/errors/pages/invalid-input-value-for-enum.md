---
title: invalid input value for enum order_status: "Paid"
description: The word is not one of the values of the enum. Capital letters count, and a new value needs a migration first. How to list and add values.
message: invalid input value for enum %s: "%s"
kind: data
related: unsafe-use-of-new-value-of-enum, invalid-input-syntax-for-type-boolean, violates-check-constraint
---
**The enum does not have this value. The words must match exactly, so `Paid` is not `paid`.** If the word is really new,
add it to the type first, in a migration that runs before the new code.

```sql setup
CREATE TYPE order_status AS ENUM ('open', 'paid', 'shipped');
CREATE TABLE orders (id integer PRIMARY KEY, status order_status);
INSERT INTO orders VALUES (1, 'open'), (2, 'paid');
```

```sql fails
UPDATE orders SET status = 'Paid' WHERE id = 1;
```

A plain read can fail too. Postgres has to turn the word into the enum before it can compare:

```sql fails
SELECT * FROM orders WHERE status = 'cancelled';
```

## See what is allowed

```sql works
SELECT enum_range(NULL::order_status);
```

## Add a value

```sql works
ALTER TYPE order_status ADD VALUE 'cancelled' AFTER 'paid';
UPDATE orders SET status = 'cancelled' WHERE id = 1;
SELECT * FROM orders ORDER BY status;
```

The rows are sorted in the order of the type, not of the alphabet. That is what `AFTER` is for. Without it, the new
value goes to the end.

You cannot take a value away again with a simple command, so think twice about the name. A value with a typing mistake
can be renamed:

```sql works
ALTER TYPE order_status RENAME VALUE 'cancelled' TO 'canceled';
SELECT * FROM orders WHERE status = 'canceled';
```

## The order of a deploy

First the migration that adds the value, then the code that writes it. The other way round, every write of the new
code fails until the migration is done. Old code that is still running must also be able to read a value that it does
not know.
