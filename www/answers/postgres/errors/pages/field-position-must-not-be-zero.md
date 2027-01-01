---
title: field position must not be zero
description: split_part counts from 1, not from 0. How to get the first and the last part, and why a part that does not exist gives no error.
message: field position must not be zero
kind: query
related: negative-substring-length-not-allowed, malformed-array-literal
---
**`split_part` counts its parts from 1, and you asked for part 0.** Most programming languages start at 0, so this slips in easily. Add
one to the number.

```sql fails
SELECT split_part('eu/de/berlin', '/', 0);
```

```sql works
SELECT split_part('eu/de/berlin', '/', 1) AS first, split_part('eu/de/berlin', '/', -1) AS last;
```

A negative number counts from the end, so you do not need to know how many parts there are.

## A part that is not there

This gives an empty text and no error, so a number that is too high can stay unnoticed:

```sql works
SELECT split_part('eu/de/berlin', '/', 9) = '' AS empty;
```

To see `null` for it, go through an array:

```sql works
SELECT (string_to_array('eu/de/berlin', '/'))[9] IS NULL AS missing;
```

## The other things that start at 1

Arrays normally start at 1 as well, and there a zero does not fail. You only get `null`. In `substring`, place 0 lies before the text, so
you ask for two letters and get one:

```sql works
SELECT (ARRAY['a', 'b'])[0] IS NULL AS array_zero, substring('abc', 0, 2) AS text_zero;
```

JSON is the exception. Its lists start at 0, as in JavaScript:

```sql works
SELECT '["a", "b"]'::jsonb -> 0 AS json_zero;
```

So when you move a piece of code from a `jsonb` list to a `text[]` or to `split_part`, check every number in it.
