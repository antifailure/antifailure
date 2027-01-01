---
title: cannot cast jsonb string to type integer
description: The arrow -> gives JSON, and a JSON string is no number even if it has only digits. Use ->> and cast the text. What changed in Postgres 18.
message: cannot cast jsonb string to type %s | cannot cast jsonb null to type %s | cannot cast jsonb array to type %s | cannot cast jsonb object to type %s | cannot cast jsonb numeric to type %s | cannot cast jsonb boolean to type %s
kind: query
related: cannot-set-path-in-scalar, cannot-extract-elements-from-a-scalar, invalid-input-syntax-for-type-integer
---
**You cast a JSON value directly, and its JSON type does not match. A `"5"` in quotes is a string for JSON, not a
number.** Take the value out as text with `->>` and cast that.

```sql setup
CREATE TABLE events (id integer PRIMARY KEY, data jsonb);
INSERT INTO events VALUES (1, '{"count": 5}'), (2, '{"count": "5"}'), (3, '{"count": null}'), (4, '{}');
```

A number works with one arrow, so the mistake is easy to miss:

```sql works
SELECT (data -> 'count')::integer AS count FROM events WHERE id = 1;
```

```sql fails
SELECT (data -> 'count')::integer AS count FROM events WHERE id = 2;
```

With two arrows, all four rows work, and also the ones without a number. One thing is stricter: a JSON number such as 5.7 is rounded by the direct cast and refused as a text, so cast it to `numeric` first:

```sql works
SELECT id, (data ->> 'count')::integer AS count FROM events ORDER BY id;
```

## A JSON null

`->>` makes a real `null` of it. With one arrow it depends on the version. Postgres 15, 16 and 17 stop:

```sql fails to=17
SELECT (data -> 'count')::integer AS count FROM events WHERE id = 3;
```

Postgres 18 and 19 give an empty value:

```sql works from=18
SELECT (data -> 'count')::integer AS count FROM events WHERE id = 3;
```

So a query that you tested on a new version can still fail on an older server.

## When it really is a list or an object

Then no cast helps, and the path is wrong. Go one level deeper:

```sql fails
SELECT ('{"count": [5, 7]}'::jsonb -> 'count')::integer;
```

```sql works
SELECT ('{"count": [5, 7]}'::jsonb #>> '{count,0}')::integer AS first;
```

With `->>`, that value would become the text `[5, 7]`, and the message would speak of an invalid input syntax.
