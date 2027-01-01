---
title: unsupported Unicode escape sequence
description: The JSON holds \u0000, a zero character that Postgres cannot store in text or jsonb. How to find it, remove it, and why json accepts it at first.
message: unsupported Unicode escape sequence
kind: data
related: invalid-byte-sequence-for-encoding-utf8, invalid-input-syntax-for-type-json
---
**The JSON contains `\u0000`, the character with the number zero, and Postgres cannot store that in a text.** Remove it before
you save. It is nearly always rubbish from a file, a device or a program that pads its texts with zeros.

```sql setup
CREATE TABLE events (id integer PRIMARY KEY, payload jsonb);
```

```sql fails
INSERT INTO events VALUES (1, '{"name": "Ada\u0000"}');
```

```sql works
INSERT INTO events VALUES (1, replace('{"name": "Ada\u0000"}', '\u0000', '')::jsonb);
SELECT payload FROM events;
```

The best place for this is your app, where you still have the texts and not the finished JSON. There, remove the zero
character from each text. In finished JSON, `\\u0000` with two backslashes is harmless text about a zero, and a simple
replace breaks it.

## json takes it and fails later

A column of type `json` keeps the text as it came, so the insert works. The error waits until somebody reads the value:

```sql works
CREATE TABLE raw_events (id integer PRIMARY KEY, payload json);
INSERT INTO raw_events VALUES (1, '{"name": "Ada\u0000", "age": 36}'), (2, '{"name": "Grace", "age": 85}');
```

```sql fails
SELECT payload ->> 'name' FROM raw_events;
```

One row like this also stops the move of the whole column to `jsonb`:

```sql fails
ALTER TABLE raw_events ALTER COLUMN payload TYPE jsonb;
```

Find the rows by their text, and repair them first:

```sql works
SELECT id FROM raw_events WHERE payload::text LIKE '%\\u0000%';
UPDATE raw_events SET payload = replace(payload::text, '\u0000', '')::json WHERE payload::text LIKE '%\\u0000%';
ALTER TABLE raw_events ALTER COLUMN payload TYPE jsonb;
```
