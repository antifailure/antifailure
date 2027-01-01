---
title: value out of range: overflow
description: A calculation with double precision or real left the range of the type. When to use numeric, and why very small results stop as well.
message: value out of range: overflow | value out of range: underflow | "%s" is out of range for type double precision | "%s" is out of range for type real
kind: query
related: integer-out-of-range, numeric-field-overflow, cannot-take-logarithm-of-zero
---
**A `double precision` ends at about 1.8e308 and a `real` at about 3.4e38, and your value lies beyond that.** Other
languages give you infinity then. Postgres stops. Use `numeric` for the calculation, or make the numbers smaller first.

```sql fails
SELECT 1e200::double precision * 1e200::double precision;
```

`numeric` has far more room:

```sql works
SELECT length((1e200::numeric * 1e200::numeric)::text) AS digits;
```

## A real is much smaller

If a value fits into `double precision` but the column is `real`, the insert fails:

```sql setup
CREATE TABLE readings (sensor integer, value real);
```

```sql fails
INSERT INTO readings VALUES (1, 1e40);
```

```sql works
ALTER TABLE readings ALTER COLUMN value TYPE double precision;
INSERT INTO readings VALUES (1, 1e40) RETURNING *;
```

## Too close to zero

The other end has a limit as well. A result that is not zero, but too small to store, is an error too:

```sql fails
SELECT exp(-1000::double precision);
```

This one is typical for statistics. A long product of small chances reaches it quickly. Add the logarithms and do not
multiply the values:

```sql works
SELECT round(sum(ln(p))::numeric, 3) AS log_of_product
FROM (SELECT 1e-10::double precision AS p FROM generate_series(1, 50)) AS chances;
```

If a tiny result may count as zero for you, stop the exponent before it goes too low:

```sql works
SELECT exp(greatest(-1000, -700)::double precision) < 1e-300 AS nearly_zero;
```
