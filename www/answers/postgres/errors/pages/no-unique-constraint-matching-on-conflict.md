---
title: there is no unique or exclusion constraint matching the ON CONFLICT specification
description: ON CONFLICT (email) needs a unique index on exactly these columns. How to see what the table has, and what to write for a partial or lower() index.
message: there is no unique or exclusion constraint matching the ON CONFLICT specification
kind: query
related: on-conflict-do-update-requires-inference-specification, duplicate-key-value-violates-unique-constraint, could-not-create-unique-index
---
**The columns in `ON CONFLICT (...)` must have a unique index on exactly these columns, and there is none.** Create it, or name
the columns of the one that you have. A normal index is not enough.

```sql setup
CREATE TABLE users (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, email text, team integer, deleted boolean DEFAULT false);
CREATE INDEX users_email ON users (email);
```

```sql fails
INSERT INTO users (email) VALUES ('ada@example.com') ON CONFLICT (email) DO NOTHING;
```

See what is there. `indisunique` has to be true:

```sql works
SELECT indexrelid::regclass AS index, indisunique, pg_get_indexdef(indexrelid) AS definition
FROM pg_index WHERE indrelid = 'users'::regclass ORDER BY 1::text;
```

```sql works
CREATE UNIQUE INDEX users_email_key ON users (email);
INSERT INTO users (email) VALUES ('ada@example.com') ON CONFLICT (email) DO NOTHING;
```

If the table has the same address twice already, the index cannot be made. Clean up first.

## All columns, not only some

An index on `(team, email)` does not serve `ON CONFLICT (email)`. The order does not matter, but the set of columns does.

## The index has a condition

For rows that are only marked as deleted, the index often covers just the living ones:

```sql setup
DROP INDEX users_email_key;
CREATE UNIQUE INDEX users_living_email ON users (email) WHERE NOT deleted;
```

```sql fails
INSERT INTO users (email) VALUES ('ada@example.com') ON CONFLICT (email) DO NOTHING;
```

Repeat the condition, and Postgres finds the index:

```sql works
INSERT INTO users (email) VALUES ('ada@example.com') ON CONFLICT (email) WHERE NOT deleted DO NOTHING;
```

## The index has a function

```sql setup
CREATE UNIQUE INDEX users_lower_email ON users (lower(email));
```

```sql works
INSERT INTO users (email) VALUES ('ADA@example.com') ON CONFLICT (lower(email)) DO NOTHING;
```

`INSERT 0 0` in the last two answers says that the row was there already.

If it works on your machine and not on the server, a migration with the index did not run there, or an earlier
`CREATE UNIQUE INDEX CONCURRENTLY` broke off and left an index that is not valid. Postgres does not use such an index here.
