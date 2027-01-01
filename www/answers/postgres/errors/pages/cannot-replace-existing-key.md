---
title: cannot replace existing key
description: jsonb_insert only adds and never replaces. The same message comes from data['a']['b'] = ... when a is a single value. Which function to use.
message: cannot replace existing key
kind: query
related: cannot-set-path-in-scalar, path-element-is-not-an-integer
---
**`jsonb_insert` adds a key that is not there yet, and this one is there already.** To add or replace, use `jsonb_set`, or
join two objects with `||`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, settings jsonb);
INSERT INTO users VALUES (1, '{"theme": "light", "beta": true}');
```

```sql fails
UPDATE users SET settings = jsonb_insert(settings, '{theme}', '"dark"') WHERE id = 1;
```

```sql works
UPDATE users SET settings = jsonb_set(settings, '{theme}', '"dark"') WHERE id = 1 RETURNING settings;
```

For several keys at once, `||` is shorter. The right side wins:

```sql works
UPDATE users SET settings = settings || '{"theme": "light", "lang": "en"}' WHERE id = 1 RETURNING settings;
```

It only looks at the outer level. An object inside is replaced as a whole and not mixed.

## The same words from a subscript

Here nobody asked for an insert. `beta` is `true`, and the update wants to put something inside of it:

```sql fails
UPDATE users SET settings['beta']['since'] = '2026' WHERE id = 1;
```

`DETAIL` says it better than the message: the path goes through a single value. Replace the whole value:

```sql works
UPDATE users SET settings['beta'] = '{"since": 2026}' WHERE id = 1 RETURNING settings;
```

## What jsonb_insert is good for

It can put an entry into the middle of a list, which `jsonb_set` cannot:

```sql works
SELECT jsonb_insert('["a", "c"]', '{1}', '"b"') AS list, jsonb_set('["a", "c"]', '{1}', '"b"') AS replaced;
```
