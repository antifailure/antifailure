---
title: table name "users" specified more than once
description: The same table is in the query twice under one name. Give each one a short name. In an UPDATE, the table does not belong into FROM again.
message: table name "%s" specified more than once
kind: query
related: invalid-reference-to-from-clause-entry, column-reference-is-ambiguous, missing-from-clause-entry-for-table
---
**The query uses the same table twice, and both have the same name. Give each its own short name.** In an `UPDATE` or
`DELETE`, the second one is probably a mistake, because the table that you change is already part of the query.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, manager_id integer);
INSERT INTO users VALUES (1, 'Ada', NULL), (2, 'Grace', 1), (3, 'Alan', 1);
```

## A table that points to itself

```sql fails
SELECT * FROM users JOIN users ON users.manager_id = users.id;
```

Choose names that say which role the table has. That is easier to read than `u1` and `u2`:

```sql works
SELECT person.name, manager.name AS manager
FROM users AS person
LEFT JOIN users AS manager ON manager.id = person.manager_id
ORDER BY person.id;
```

The `LEFT JOIN` keeps Ada, who has no manager.

## The same join twice

Code that adds a join for each filter can add the same table two times. An order has a shipping and a billing address,
for example. If both filters mean the same row, one join is enough. If they mean different rows, each join needs its own
name, or the result is wrong.

## In an UPDATE

SQL Server repeats the table after `FROM`. In Postgres this is a second copy of it:

```sql fails
UPDATE users SET name = upper(users.name) FROM users JOIN users AS m ON m.id = users.manager_id;
```

```sql works
UPDATE users SET name = upper(users.name) FROM users AS m WHERE m.id = users.manager_id;
SELECT id, name FROM users ORDER BY id;
```

Be careful with the quick fix of a short name for the first copy. `UPDATE users SET ... FROM users AS u` runs, but nothing
connects the two copies, and all rows are changed instead of a few. You need a condition such as `u.id = users.id`.
