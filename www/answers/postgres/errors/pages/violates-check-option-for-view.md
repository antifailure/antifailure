---
title: new row violates check option for view "active_users"
description: A write through a view would make a row that the view itself cannot show. What WITH CHECK OPTION protects, and where to write instead.
message: new row violates check option for view "%s"
kind: data
related: violates-check-constraint, violates-row-level-security-policy
---
**You wrote through a view that only shows some rows, and the result would not be one of them.** The view was made with `WITH CHECK OPTION`, which
forbids that. Send values that fit the view, or write to the table behind it.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, active boolean NOT NULL DEFAULT true);
CREATE VIEW active_users AS SELECT * FROM users WHERE active WITH CHECK OPTION;
INSERT INTO active_users VALUES (1, 'Ada'), (2, 'Grace');
```

```sql fails
UPDATE active_users SET active = false WHERE id = 1;
```

Adding such a row is refused as well:

```sql fails
INSERT INTO active_users VALUES (3, 'Alan', false);
```

## Write to the table

To switch a user off, the view is simply the wrong door:

```sql works
UPDATE users SET active = false WHERE id = 1;
SELECT * FROM active_users;
```

## What happens without the option

A view without it takes the change, and the row is gone from the view at once. To the app it looks as if its own update deleted
something:

```sql works
CREATE OR REPLACE VIEW active_users AS SELECT * FROM users WHERE active;
UPDATE active_users SET active = false WHERE id = 2;
SELECT count(*) FROM active_users;
```

So the option is worth keeping. It matters most where a view separates customers. Without it, a program that may only use the
view of customer 1 can write rows for customer 2, and it cannot even see that it did.

## Views on views

`WITH CHECK OPTION` checks the conditions of all views below as well. `WITH LOCAL CHECK OPTION` checks only the view that you name, and
those below that have the option themselves. If the message names a view that you never wrote to, it is one of those.
