---
title: negative substring length not allowed
description: substring got a length below zero, usually because position found nothing and gave 0. Why split_part is safer for cutting text at a sign.
message: negative substring length not allowed
kind: query
related: field-position-must-not-be-zero, cannot-take-logarithm-of-zero
---
**The length you gave to `substring` or `substr` is negative. Look for `position(...) - 1`. If the sign is not in the text, `position`
gives 0, and the length becomes -1.** Use `split_part`, which does not need a position.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text);
INSERT INTO users VALUES (1, 'ada@example.com'), (2, 'grace');
```

```sql fails
SELECT id, substring(email FROM 1 FOR position('@' IN email) - 1) AS name FROM users;
```

```sql works
SELECT id, split_part(email, '@', 1) AS name FROM users ORDER BY id;
```

If the sign is missing, `split_part` gives the whole text. If you want `null` in that case, use a pattern:

```sql works
SELECT id, substring(email FROM '^(.*)@') AS name FROM users ORDER BY id;
```

## Taking something off the end

`substring(text, 1, length(text) - 3)` has the same weak point for short texts. `left` with a negative number does it without
an error:

```sql fails
SELECT substring('ab', 1, length('ab') - 3);
```

```sql works
SELECT left('report.csv', -4) AS name, left('ab', -3) AS too_short;
```

## In an index

An index on such an expression makes it worse. Then not only a report fails, but every insert of a row that does not have the
sign:

```sql works
DELETE FROM users WHERE id = 2;
CREATE INDEX ON users (substring(email FROM 1 FOR position('@' IN email) - 1));
```

```sql fails
INSERT INTO users VALUES (2, 'grace');
```
