---
title: column "u" of relation "users" does not exist
description: The column that you want to write is not in the table. A frequent cause is a table name in front of the column after SET. With the other causes.
message: column "%s" of relation "%s" does not exist
kind: query
related: column-does-not-exist, insert-has-more-expressions-than-target-columns, column-specified-more-than-once
---
**The statement wants to write or change a column that this table does not have.** If the name in the message is your
table or its short name, remove it: after `SET`, Postgres wants the column alone.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text);
CREATE TABLE imports (user_id integer, email text);
INSERT INTO users VALUES (1, 'Ada', NULL);
INSERT INTO imports VALUES (1, 'ada@example.com');
```

## A table name after SET

```sql fails
UPDATE users u SET u.email = i.email FROM imports i WHERE i.user_id = u.id;
```

Postgres reads `u.email` as the field `email` inside a column `u`. In MySQL this form is allowed, so it comes along
with old queries. On the right side of `=` the short name is fine:

```sql works
UPDATE users u SET email = i.email FROM imports i WHERE i.user_id = u.id;
SELECT * FROM users;
```

Postgres 17 and newer add a hint that says the same.

## A name that is wrong or not there yet

```sql fails
INSERT INTO users (id, name, phone) VALUES (2, 'Grace', '555 0100');
```

See what the table has on this server:

```sql works
SELECT column_name, data_type FROM information_schema.columns
WHERE table_name = 'users' ORDER BY ordinal_position;
```

If the column is in your migrations but not in this list, they did not all run on this database. An app that was
deployed before its migration gives this error for every insert until the migration is through.

## In a migration that runs twice

```sql fails
ALTER TABLE users DROP COLUMN phone;
```

```sql works
ALTER TABLE users DROP COLUMN IF EXISTS phone;
```

`IF EXISTS` turns the error into a notice. That is fine for a removal. Do not use it to hide a typing mistake: a
wrong name passes just as quietly.
