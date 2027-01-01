---
title: numeric field overflow
description: numeric(5,2) has room for three digits before the point, not five. How to read precision and scale, and how to make the column bigger.
message: numeric field overflow
kind: data
related: integer-out-of-range, value-too-long-for-type-character-varying, value-out-of-range-overflow
---
**The number has too many digits before the decimal point. In `numeric(5,2)`, the 5 counts all digits, and 2 of them are
behind the point, so 999.99 is the most.** Make the first number bigger, or use `numeric` without limits.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, price numeric(5,2));
```

```sql fails
INSERT INTO products VALUES (1, 1250);
```

`DETAIL` does the sum for you: the value has to be smaller than 10^3, which is 1000.

## Rounding can push it over

Digits behind the point that do not fit are rounded, and that is not an error:

```sql works
INSERT INTO products VALUES (1, 19.996) RETURNING price;
```

But a value just below the limit can round up to one that is too big:

```sql fails
INSERT INTO products VALUES (2, 999.995);
```

## Make room

```sql works
ALTER TABLE products ALTER COLUMN price TYPE numeric(12,2);
INSERT INTO products VALUES (2, 999.995), (3, 1250) RETURNING *;
```

The room before the point is the first number minus the second. So `numeric(12,9)` looks bigger, but has the same
three digits there as before:

```sql fails
ALTER TABLE products ALTER COLUMN price TYPE numeric(12,9);
```

## When it is not a column

The same limits work in a cast. A percentage as `numeric(3,2)` is a trap, because 10 is too much for it already:

```sql fails
SELECT (25 / 200.0 * 100)::numeric(3,2) AS percent;
```

```sql works
SELECT round(25 / 200.0 * 100, 2) AS percent;
```

`round` sets the digits behind the point and does not limit the ones before it.
