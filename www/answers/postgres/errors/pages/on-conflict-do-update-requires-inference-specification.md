---
title: ON CONFLICT DO UPDATE requires inference specification or constraint name
description: DO UPDATE has to know which unique rule was hit. Name the columns after ON CONFLICT. What to do when the table has two unique columns.
message: ON CONFLICT DO UPDATE requires inference specification or constraint name
kind: query
related: no-unique-constraint-matching-on-conflict, on-conflict-do-update-not-supported-with-exclusion, duplicate-key-value-violates-unique-constraint
---
**`DO UPDATE` must know which unique column decides that a row is there already. Name it: `ON CONFLICT (email) DO UPDATE`.** Only
`DO NOTHING` works without it.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text UNIQUE, name text);
INSERT INTO users VALUES (1, 'ada@example.com', 'Ada'), (2, 'grace@example.com', 'Grace');
```

```sql fails
INSERT INTO users VALUES (1, 'ada@example.com', 'Ada L.')
ON CONFLICT DO UPDATE SET name = excluded.name;
```

```sql works
INSERT INTO users VALUES (1, 'ada@example.com', 'Ada L.')
ON CONFLICT (email) DO UPDATE SET name = excluded.name;
```

## Why Postgres asks

This table has two unique columns. A new row can hit one old row with its `id` and another one with its `email`. Then it is not
clear which of the two should change. MySQL has `ON DUPLICATE KEY UPDATE` without a column, and changes one of them.

With a column named, only a hit on that column is handled. A hit on the other one is still an error of the usual kind:

```sql works
INSERT INTO users VALUES (3, 'ada@example.com', 'Ada B.')
ON CONFLICT (email) DO UPDATE SET name = excluded.name
RETURNING *;
```

The new `id` 3 was not used. The old row stays and only gets the new name.

## If any of them may be hit

Without `DO UPDATE` you do not have to choose:

```sql works
INSERT INTO users VALUES (2, 'ada@example.com', 'Someone') ON CONFLICT DO NOTHING;
```

`MERGE`, which is there since Postgres 15, takes any condition. But two sessions at the same time can both decide to insert, and
then one of them gets a duplicate key error. `ON CONFLICT` does not have this gap.

## The name of the rule

```sql works
INSERT INTO users VALUES (1, 'ada@example.com', 'Ada')
ON CONFLICT ON CONSTRAINT users_email_key DO UPDATE SET name = excluded.name;
```

This works too, but it breaks when somebody gives the constraint another name. It also needs a constraint. A unique index alone
has no such name.
