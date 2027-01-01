---
title: cannot set path in scalar
description: jsonb_set can only change an object or an array, and the column holds a single value, often a JSON null. How to start from an empty object.
message: cannot set path in scalar | cannot delete path in scalar | cannot delete from scalar
kind: data
related: cannot-replace-existing-key, path-element-is-not-an-integer, cannot-extract-elements-from-a-scalar, cannot-cast-jsonb-to-type
---
**You want to change a key inside a JSON value, but the value is a single word, a number or a JSON `null`, so there is no
inside.** Replace such a value with an empty object `{}` first. Then the key can be set.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, settings jsonb);
INSERT INTO users VALUES (1, '{"theme": "light"}'), (2, 'null'), (3, NULL);
```

```sql fails
UPDATE users SET settings = jsonb_set(settings, '{theme}', '"dark"');
```

## The row that does not fail

User 3 has no value at all. There, `jsonb_set` gives `null` again. The update says that it worked, and nothing was saved:

```sql works
UPDATE users SET settings = jsonb_set(settings, '{theme}', '"dark"') WHERE id = 3;
SELECT id, settings FROM users WHERE id = 3;
```

## Start from an object

This works for all three. Whatever is not an object counts as an empty one. If a row holds an array or a text, that value is lost, so look at
such rows first:

```sql works
UPDATE users
SET settings = jsonb_set(CASE jsonb_typeof(settings) WHEN 'object' THEN settings ELSE '{}' END, '{theme}', '"dark"');
SELECT * FROM users ORDER BY id;
```

Then keep it that way:

```sql works
ALTER TABLE users
  ALTER COLUMN settings SET DEFAULT '{}',
  ALTER COLUMN settings SET NOT NULL,
  ADD CHECK (jsonb_typeof(settings) = 'object');
```

## Taking a key away

The minus sign and `#-` have the same limit:

```sql fails
SELECT '"light"'::jsonb - 'theme';
```

```sql fails
SELECT '"light"'::jsonb #- '{theme}';
```

If you see this on a value that looks like an object, look for quotes around it. An object that was turned into text twice is one
long JSON string. `#>> '{}'` takes the outer quotes off:

```sql works
SELECT jsonb_typeof('"{\"theme\": \"light\"}"'::jsonb) AS type,
       ('"{\"theme\": \"light\"}"'::jsonb #>> '{}')::jsonb - 'theme' AS repaired;
```
