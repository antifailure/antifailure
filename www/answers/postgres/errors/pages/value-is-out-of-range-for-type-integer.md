---
title: value "3000000000" is out of range for type integer
description: The number arrived as text and is too big for the type that Postgres reads it as. Why the same query works without quotes, and what to change.
message: value "%s" is out of range for type integer | value "%s" is out of range for type bigint | value "%s" is out of range for type smallint
kind: data
related: integer-out-of-range, invalid-input-syntax-for-type-integer, value-out-of-range-overflow
---
**Postgres tried to read this text as an `integer`, and the number is too big for one.** The value shows you what was
sent. Use a `bigint` for the column or the parameter, or refuse such a number before the query.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, phone text);
INSERT INTO orders VALUES (1, '4915123456789');
```

```sql fails
SELECT * FROM orders WHERE id = '3000000000';
```

Without the quotes, the same question gets an answer:

```sql works
SELECT * FROM orders WHERE id = 3000000000;
```

A number without quotes is a `bigint` here, because it does not fit into an `integer`, and the two can be compared.
Text in quotes has no type of its own, so Postgres takes the type of the other side, and that is `integer`. Many
drivers send their parameters as text, so an app gets the first case.

## Say how the value has to be read

```sql works
SELECT * FROM orders WHERE id = '3000000000'::bigint;
```

Now a number that is too big finds nothing, which is the honest answer for a link such as `/orders/3000000000`.

## It is not a number at all

Phone numbers, card numbers and long codes consist of digits, but nobody calculates with them. They also lose their
zeros at the front:

```sql fails
SELECT '0049151234567'::integer;
```

```sql works
SELECT '0049151234567'::bigint AS as_number, '0049151234567'::text AS as_text;
```

Keep them as `text`. `integer out of range` is the sister of this message. There the value was a number already, and
it became too big in a calculation or on its way into the column.
