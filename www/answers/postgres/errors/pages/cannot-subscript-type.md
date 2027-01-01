---
title: cannot subscript type json because it does not support subscripting
description: Square brackets work on arrays and, since Postgres 14, on jsonb. For json and text there are other ways. Which one to use, and where the counting starts.
message: cannot subscript type %s because it does not support subscripting
kind: query
related: column-notation-applied-to-a-type-that-is-not-composite, op-any-all-requires-array-on-right-side, operator-does-not-exist
---
**Brackets such as `[1]` or `['name']` work for arrays, for `jsonb` and for a few other types such as `hstore`. This value is something else.** For `json`, use
`->` and `->>`, or make the column `jsonb`. For a text, use `substr` or split it first.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, settings json, path text);
INSERT INTO users VALUES (1, 'Ada', '{"color": "red", "size": 3}', 'home/ada/files');
```

## A json column

```sql fails
SELECT settings['color'] FROM users;
```

```sql works
SELECT settings ->> 'color' AS color FROM users;
```

`->>` gives a text. `->` gives JSON again, with quotes around a text. Brackets on `jsonb` are like `->`:

```sql works
ALTER TABLE users ALTER COLUMN settings TYPE jsonb USING settings::jsonb;
SELECT settings['color'] AS with_brackets, settings ->> 'color' AS as_text FROM users;
```

So a comparison such as `settings['color'] = 'red'` does not work as you may think. The right side would have to be JSON, with
quotes inside: `'"red"'`.

For a big table this change of type writes the whole table anew, and nobody can use it in the meantime.

## A text

```sql fails
SELECT path[1] FROM users;
```

If you want a letter, `substr(path, 1, 1)` gives it. If you want a part between two signs:

```sql works
SELECT split_part(path, '/', 2) AS second_part, (string_to_array(path, '/'))[2] AS same FROM users;
```

The extra brackets around the function are needed. Without them you get a syntax error.

## Where counting starts

An array starts at 1, and a list in `jsonb` starts at 0. Neither complains about a place that does not exist:

```sql works
SELECT (ARRAY['a', 'b'])[0] AS array_0, (ARRAY['a', 'b'])[1] AS array_1, ('["a", "b"]'::jsonb)[0] AS json_0;
```
