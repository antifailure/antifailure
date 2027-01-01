---
title: column "user_id" referenced in foreign key constraint does not exist
description: The foreign key names a column that one of the two tables does not have. The message does not say which table, so check both.
message: column "%s" referenced in foreign key constraint does not exist
kind: migration
related: there-is-no-unique-constraint-matching-given-keys, column-already-exists
---
**A foreign key does not create its column. Add the column first, or in the same statement.** The message can also mean a
column in the other table, and it does not tell you which one, so look at both.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, "customerId" integer);
```

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (user_id) REFERENCES users (id);
```

If the column is new, this is the short form. It adds the column and the foreign key together:

```sql works
ALTER TABLE orders ADD COLUMN user_id integer REFERENCES users (id);
```

## The missing column is in the other table

The text is the same, and now it is about `users`:

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (user_id) REFERENCES users (user_id);
```

`users` calls it `id`. Read the message together with your statement, and look for the name first in one table and then in
the other:

```sql works
SELECT table_name, column_name FROM information_schema.columns
WHERE table_name IN ('users', 'orders') ORDER BY table_name, ordinal_position;
```

## The name has a capital letter

```sql fails
ALTER TABLE orders ADD FOREIGN KEY (customerId) REFERENCES users (id);
```

The message says `customerid`, all small. Without quotes Postgres makes small letters out of your name, but the column was
made with quotes. So write the quotes here too:

```sql works
ALTER TABLE orders ADD FOREIGN KEY ("customerId") REFERENCES users (id);
```
