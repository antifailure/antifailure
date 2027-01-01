---
title: could not determine polymorphic type because input has type unknown
description: A function that takes any type got a text in quotes, which has no type yet. Add a cast. Common with to_jsonb, array_length and your own functions.
message: could not determine polymorphic type because input has type %s | could not determine polymorphic type %s because input has type %s
kind: query
related: could-not-determine-data-type-of-parameter, function-is-not-unique, cannot-determine-type-of-empty-array
---
**The function accepts every type, so it depends on you to say which one this is. A text in quotes or a bare `NULL` has none
yet.** Add a cast, for example `'hello'::text`.

```sql fails
SELECT to_jsonb('hello');
```

```sql works
SELECT to_jsonb('hello'::text);
```

You may wonder why `length('hello')` works. That function takes a `text`, so Postgres knows what to make of the quotes.
`to_jsonb` takes `anyelement`, which means "whatever you give me".

## Array functions

They have the same difficulty with an array that is written as a text:

```sql fails
SELECT array_length('{1,2,3}', 1);
```

```sql works
SELECT array_length('{1,2,3}'::integer[], 1);
```

The type is not only a formality. `'{1,2,3}'` could be three numbers or three texts, and the biggest one or the order would then
be another.

## Your own functions

```sql setup
CREATE FUNCTION first_known(a anyelement, b anyelement) RETURNS anyelement
LANGUAGE sql AS 'SELECT coalesce(a, b)';
```

One value with a type is enough, because all arguments of `anyelement` must have the same one:

```sql works
SELECT first_known(NULL, 5);
```

```sql fails
SELECT first_known(NULL, 'guest');
```

```sql works
SELECT first_known(NULL, 'guest'::text);
```

If such a function is only ever used for texts, declare it with `text`. It is easier to call, and you will not see this message.

## From an app

A driver that sends a value without a type gets here as well, or to the message about the data type of a parameter. Write the
cast into the query, as in `to_jsonb($1::text)`. Then it does not matter what the driver does.
