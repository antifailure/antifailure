---
title: value too long for type character varying(20)
description: The text has more characters than the column allows, and Postgres does not say which column. How to find it, make it wider, or cut the text.
message: value too long for type character varying(%d) | value too long for type character(%d)
kind: data
related: numeric-field-overflow, violates-check-constraint, invalid-input-syntax-for-type-integer
---
**The text is longer than the column allows. The number in the message is the limit, not the length of your text.**
Make the column wider, or shorten the text before you send it. Nothing was cut and nothing was saved.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name varchar(10), city varchar(20), country char(2));
```

```sql fails
INSERT INTO users VALUES (1, 'Ada', 'Llanfairpwllgwyngyllgogerychwyrndrobwll', 'GB');
```

## Find the column

The message does not name the column. List the columns that have this limit:

```sql works
SELECT column_name, data_type, character_maximum_length AS max
FROM information_schema.columns
WHERE table_name = 'users' AND character_maximum_length IS NOT NULL
ORDER BY ordinal_position;
```

## Make it wider

```sql works
ALTER TABLE users ALTER COLUMN city TYPE varchar(100);
INSERT INTO users VALUES (1, 'Ada', 'Llanfairpwllgwyngyllgogerychwyrndrobwll', 'GB');
```

If the limit has no reason, use `text`. It is stored in the same way and has no limit to guess.
[Making a varchar longer is quick, making it shorter is not](/answers/postgres/change-varchar-length).

## Characters, not bytes

The limit counts characters. Ten letters with accents fit, although they need twenty bytes:

```sql works
INSERT INTO users (id, name) VALUES (2, 'éééééééééé');
SELECT length(name), octet_length(name) FROM users WHERE id = 2;
```

## A cast cuts without a word

An insert refuses long text, but an explicit cast to the same type cuts it. So a cast makes the error go away and
loses data:

```sql works
SELECT 'Alexandria'::varchar(4) AS name;
```

If you do want to cut, write `left(name, 10)`, so that the next reader sees that it is on purpose.
