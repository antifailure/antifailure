---
title: operator does not exist: integer = text
description: The two sides of a comparison have different types, and Postgres does not convert between them by itself. Which side to cast, and why it matters.
message: operator does not exist: %s
kind: query
related: function-does-not-exist, argument-of-where-must-be-type-boolean, op-any-all-requires-array-on-right-side, union-types-cannot-be-matched
---
**The types on the two sides do not fit together, and Postgres has no operator for this pair.** Cast one side so that
both are the same. If a column takes part, cast the other side, because an index on the column only helps while the
column stays as it is.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE events (id integer PRIMARY KEY, user_id text, happened timestamptz);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO events VALUES (10, '1', '2026-01-10 09:00+00'), (11, 'guest', '2026-02-11 09:00+00');
```

## A join between a number and a text

```sql fails
SELECT name, happened FROM users JOIN events ON users.id = events.user_id;
```

The message names the left type first. There are two ways to make them equal, and only one of them is safe here. A cast
to `integer` stops at the first `user_id` that is not a number, such as `guest`. Text can hold everything:

```sql works
SELECT name, happened FROM users JOIN events ON users.id::text = events.user_id;
```

In the long run, give the column the type of the one that it points to.

## A number that arrives as a text

```sql fails
SELECT name FROM users WHERE id = '2'::text;
```

`WHERE id = '2'` without the cast works, because a plain text in quotes has no type yet. This is why the query runs when
you type it by hand and fails in the app: the driver says that its value is a text. Cast the parameter, or send a
number:

```sql works
SELECT name FROM users WHERE id = '2'::text::integer;
```

## LIKE on something that is not a text

```sql fails
SELECT id FROM events WHERE happened LIKE '2026-01%';
```

`~~` in the message is the inner name of `LIKE`. For a time, ask for a range. It can use an index too:

```sql works
SELECT id FROM events WHERE happened >= '2026-01-01' AND happened < '2026-02-01';
```

## The type comes from an extension

The operators of an extension are in a schema too. If that schema is not in your `search_path`, you can still name the
type, but its operators are not found:

```sql fails
CREATE SCHEMA extensions;
CREATE EXTENSION hstore SCHEMA extensions;
SELECT 'color=>red'::extensions.hstore -> 'color';
```

```sql works
SET search_path = public, extensions;
SELECT 'color=>red'::hstore -> 'color' AS color;
```
