---
title: cannot take logarithm of zero
description: ln and log have no answer for zero or less, and sqrt has none below zero. Postgres stops the query. How to keep those rows and still get a result.
message: cannot take logarithm of zero | cannot take logarithm of a negative number | cannot take square root of a negative number | zero raised to a negative power is undefined | a negative number raised to a non-integer power yields a complex result
kind: query
related: division-by-zero, value-out-of-range-overflow
---
**One row has a zero or a negative number, and there is no logarithm for it. A square root fails only for a negative one.** Turn that value into `null` before the
function sees it, with `NULLIF` or `CASE`. Then only that row has no result.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, views integer);
INSERT INTO posts VALUES (1, 1000), (2, 0), (3, 50);
```

```sql fails
SELECT id, ln(views) FROM posts ORDER BY id;
```

```sql works
SELECT id, round(ln(NULLIF(views, 0))::numeric, 2) AS score FROM posts ORDER BY id;
```

## A score for everybody

For a ranking you may want a number for posts without views, too. A common way is to add one first:

```sql works
SELECT id, round(ln(views + 1)::numeric, 2) AS score FROM posts ORDER BY score DESC;
```

A small number such as 0.0001 in place of zero is a poor choice. It gives a strongly negative value, and it depends on
your small number how strongly.

## Square roots

A negative number under a root often means that an earlier step is wrong. A variance that was worked out by hand with
rounded numbers can end just below zero:

```sql fails
SELECT sqrt(2.33 - 2.34);
```

```sql works
SELECT sqrt(greatest(2.33 - 2.34, 0)) AS by_hand, stddev_pop(views) > 0 AS built_in FROM posts;
```

Postgres has `stddev_pop` and `stddev_samp`, so there is no need for the formula at all.

## Powers

A negative power divides, so zero does not work there. And a root written as a power fails for negative numbers:

```sql fails
SELECT power(0, -1);
```

```sql fails
SELECT power(-8, 1.0 / 3);
```

```sql works
SELECT cbrt(-8);
```
