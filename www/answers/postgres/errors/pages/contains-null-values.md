---
title: column "email" of relation "users" contains null values
description: Postgres will not set NOT NULL, or add a NOT NULL column, while a row has no value. How to find those rows, fill them and try again.
message: column "%s" of relation "%s" contains null values
kind: migration
related: violates-not-null-constraint, check-constraint-is-violated-by-some-row
---
**You asked for `NOT NULL`, but at least one row that is already in the table has no value.** Fill those rows
first, or give the new column a default. Nothing was changed: the statement was undone as a whole.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text);
INSERT INTO users VALUES (1, 'Ada', 'ada@example.com'), (2, 'Grace', NULL);
```

```sql fails
ALTER TABLE users ALTER COLUMN email SET NOT NULL;
```

## The same message for a new column

This one surprises people, because the column does not exist yet. Postgres would have to put something in the
old rows, and you did not say what:

```sql fails
ALTER TABLE users ADD COLUMN country text NOT NULL;
```

On an empty table the same statement works. That is why it passes in tests and stops in production.

A default in the same statement solves it:

```sql works
ALTER TABLE users ADD COLUMN country text NOT NULL DEFAULT 'unknown';
```

## Fix a column that is there already

The message does not say which rows are empty, so ask:

```sql works
SELECT id, name FROM users WHERE email IS NULL;
```

Decide what they should get. An invented value is not always better than an empty one, so talk to whoever uses the
column. Then fill them and set the rule:

```sql works
UPDATE users SET email = 'unknown-' || id || '@example.com' WHERE email IS NULL;
ALTER TABLE users ALTER COLUMN email SET NOT NULL;
```

If your app still writes empty values, new ones can arrive between the two statements. Change the app first.

On a big table, `SET NOT NULL` also stops all reads while it looks at every row.
[There is a way around that](/answers/postgres/set-not-null).
