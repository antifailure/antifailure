---
title: must be owner of table orders
description: ALTER TABLE, CREATE INDEX and DROP are for the owner only, and no GRANT changes that. How to let a migration role act as the owner.
message: must be owner of table %s | must be owner of view %s | must be owner of sequence %s | must be owner of function %s | must be owner of schema %s | must be owner of index %s | must be owner of type %s
kind: access
related: permission-denied-for-table, cannot-change-owner-of-sequence, must-be-owner-of-extension
---
**Only the owner can change the structure of a table, and there is no right that you could grant for it.** Run the migration as the owner, or make your role a member of the role that owns
the table.

```sql setup
CREATE ROLE ada;
CREATE ROLE deploy;
GRANT CREATE ON SCHEMA public TO ada, deploy;
SET ROLE ada;
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
RESET ROLE;
GRANT ALL ON orders TO deploy;
SET ROLE deploy;
```

`deploy` has every right on the table, and still:

```sql fails
ALTER TABLE orders ADD COLUMN note text;
```

An index belongs to the table, so it is the same:

```sql fails
CREATE INDEX orders_total ON orders (total);
```

The other kinds of objects follow the same rule, and the message names the kind:

```sql setup
RESET ROLE;
CREATE SCHEMA reports AUTHORIZATION ada;
GRANT USAGE ON SCHEMA reports TO deploy;
SET ROLE ada;
CREATE VIEW reports.big AS SELECT id FROM orders WHERE total > 100;
CREATE SEQUENCE reports.numbers;
CREATE TYPE reports.size AS ENUM ('s', 'l');
CREATE FUNCTION reports.one() RETURNS integer LANGUAGE sql AS 'SELECT 1';
SET ROLE deploy;
```

```sql fails
ALTER VIEW reports.big RENAME TO large;
ALTER SEQUENCE reports.numbers RESTART;
ALTER TYPE reports.size ADD VALUE 'xl';
ALTER FUNCTION reports.one() STABLE;
DROP INDEX orders_pkey;
DROP SCHEMA reports;
```

This is what happens when somebody makes a table by hand with a personal account and the migrations run with another one.

## See who owns what

```sql works
SELECT tablename, tableowner FROM pg_tables WHERE schemaname = 'public';
```

## Give the table to the right role

One role should own everything, and all migrations should run as that role:

```sql works
RESET ROLE;
ALTER TABLE orders OWNER TO deploy;
SET ROLE deploy;
ALTER TABLE orders ADD COLUMN note text;
```

To move all things of one person in this database at once. If they own whole databases, those move as well:

```sql works
RESET ROLE;
REASSIGN OWNED BY ada TO deploy;
```

## More than one person

Make a role that nobody signs in with, let it own the tables, and make the people members of it. A member counts as the owner:

```sql works
CREATE ROLE shop_owner NOLOGIN;
GRANT shop_owner TO ada, deploy;
ALTER TABLE orders OWNER TO shop_owner;
SET ROLE ada;
ALTER TABLE orders ADD COLUMN paid_on date;
```

One trap is left. A new table belongs to the person who made it, not to the group. So each migration should start with `SET ROLE shop_owner`.

The app itself should not be a member. It needs rights on the rows, and not the right to drop the table.
