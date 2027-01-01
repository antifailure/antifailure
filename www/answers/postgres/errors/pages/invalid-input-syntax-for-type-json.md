---
title: invalid input syntax for type json
description: The text is not valid JSON. Single quotes, an empty string or a bare word are the usual reasons. How to read the details and build JSON safely.
message: invalid input syntax for type json
kind: data
related: unsupported-unicode-escape-sequence, cannot-extract-elements-from-a-scalar, malformed-array-literal, invalid-input-syntax-for-type-uuid
---
**The text that you sent is not JSON. `DETAIL` names the first thing that Postgres could not read, and `CONTEXT` shows
the place.** The message is the same for `json` and `jsonb`. Let a library write the JSON, and do not put it together
by hand.

```sql setup
CREATE TABLE events (id integer PRIMARY KEY, payload jsonb);
```

## Single quotes

JSON only knows double quotes. A Python dictionary that was turned into text has single ones:

```sql fails
INSERT INTO events VALUES (1, '{''name'': ''Ada''}');
```

In Python, use `json.dumps(value)` and not `str(value)`.

## A bare word

A string in JSON has quotes of its own. Without them it is no JSON:

```sql fails
INSERT INTO events VALUES (1, 'hello');
```

```sql works
INSERT INTO events VALUES (1, '"hello"'), (2, to_jsonb('hello'::text));
SELECT * FROM events;
```

Numbers, `true`, `false` and `null` need no quotes. That is why such a bug can stay hidden until the first word
arrives.

## An empty string

```sql fails
INSERT INTO events VALUES (3, '');
```

"The input string ended unexpectedly" also comes when the text was cut in the middle, for example by a log or by a
column with a limit. For an empty one, save `null`.

## Build it in SQL

If you glue text together, the first name with a quote in it breaks the result. These functions add the quotes and
escapes for you:

```sql works
SELECT jsonb_build_object('name', 'Grace "Amazing" Hopper', 'age', 85);
```
