---
title: invalid input syntax for type boolean: "enabled"
description: Why Postgres accepts t and of but rejects o and enabled, and how to convert your own labels to true or false.
message: invalid input syntax for type boolean: "%s"
kind: data
related: invalid-input-syntax-for-type-integer, invalid-input-value-for-enum
---
**Postgres accepts `true`, `yes`, `on`, `1` and their opposites. It also accepts clear abbreviations, but not `enabled`.**
Convert your own labels to booleans before saving them. Decide separately what an empty string means.

```sql setup
CREATE TABLE settings (name text PRIMARY KEY, active boolean);
```

```sql fails
INSERT INTO settings VALUES ('newsletter', 'enabled');
```

## What it does read

Capital letters and spaces around the word do not matter, and the first letters are enough as long as they are clear:

```sql works
SELECT 'TRUE'::boolean, ' yes '::boolean, 'on'::boolean, '1'::boolean, 't'::boolean, 'of'::boolean;
```

A single `o` could be `on` or `off`, so it fails:

```sql fails
SELECT 'o'::boolean;
```

## Use your own words

```sql works
INSERT INTO settings
SELECT name, state = 'enabled'
FROM (VALUES ('newsletter', 'enabled'), ('beta', 'disabled')) AS import (name, state)
RETURNING *;
```

Be careful: with this, a word with a typing mistake silently becomes false. A `CASE` without an `ELSE` gives `null`
for a word that you did not expect, and a column with `NOT NULL` then refuses it:

```sql works
SELECT state, CASE state WHEN 'enabled' THEN true WHEN 'disabled' THEN false END AS active
FROM (VALUES ('enabled'), ('disabled'), ('enabeld')) AS import (state);
```

## The checkbox

An HTML checkbox without a value sends `on` when it is ticked, which Postgres reads. When it is not ticked, the
browser sends nothing. If your code makes an empty string of that, you get this error for exactly the people who did
not tick the box.
