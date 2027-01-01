---
title: cached plan must not change result type
description: A table changed while the app was connected, and an old prepared SELECT * no longer fits. Why it comes after a deploy, and how to avoid it.
message: cached plan must not change result type
kind: migration
related: current-transaction-is-aborted, structure-of-query-does-not-match-function-result-type
---
**A connection prepared this query before a migration changed the table, and now the query would return other columns.** Prepare it again, or open a new
connection. To avoid it, name the columns and do not write `SELECT *`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada');
PREPARE all_columns AS SELECT * FROM users;
PREPARE named_columns AS SELECT id, name FROM users;
```

A migration in another session adds a column:

```sql works b
ALTER TABLE users ADD COLUMN email text;
```

```sql fails
EXECUTE all_columns;
```

You may never have written `PREPARE`. Many drivers do it by themselves for a query that comes again and again.

## Named columns go on

```sql works
EXECUTE named_columns;
```

A new column does not matter to this one. But if the type of a column in the list changes, it fails as well:

```sql works b
ALTER TABLE users ALTER COLUMN id TYPE bigint;
```

```sql fails
EXECUTE named_columns;
```

## Repair the running app

```sql works
DEALLOCATE ALL;
PREPARE all_columns AS SELECT * FROM users;
EXECUTE all_columns;
```

In an app, this means new connections. Restart it after the migration, or empty its connection pool. Some drivers notice the error and prepare again by themselves. Inside a
transaction that mostly fails, because the transaction is broken by then and has to run again from the start.

`DISCARD PLANS` sounds right and does not help. It throws the plan away, but the statement still promises its old columns:

```sql works b
ALTER TABLE users ADD COLUMN country text;
```

```sql works
DISCARD PLANS;
```

```sql fails
EXECUTE all_columns;
```
