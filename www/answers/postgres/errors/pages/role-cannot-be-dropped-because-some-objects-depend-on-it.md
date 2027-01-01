---
title: role "ada" cannot be dropped because some objects depend on it
description: The role still owns tables or has rights, maybe in another database. How to hand everything over and drop the role without losing data.
message: role "%s" cannot be dropped because some objects depend on it
kind: access
related: role-already-exists, must-be-owner-of-table, cannot-drop-because-other-objects-depend-on-it
---
**The role still owns something or has rights somewhere. Hand over what it owns with `REASSIGN OWNED`, then remove its rights with `DROP OWNED`.** Keep this order. The other way round, `DROP OWNED` deletes the tables.

```sql setup
CREATE ROLE ada;
CREATE ROLE shop_owner;
CREATE TABLE products (id integer PRIMARY KEY);
GRANT SELECT ON products TO ada;
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (1, 20);
ALTER TABLE orders OWNER TO ada;
```

```sql fails
DROP ROLE ada;
```

`DETAIL` shows both kinds: `owner of` and `privileges for`.

## Hand over, then clean up

```sql works
REASSIGN OWNED BY ada TO shop_owner;
DROP OWNED BY ada;
DROP ROLE ada;
SELECT tablename, tableowner FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename;
SELECT * FROM orders;
```

After the first statement, `ada` owns nothing any more. So the second one only takes away the rights. The name `DROP OWNED` sounds as if it were only about what somebody owns, but the rights are a part of it.

## Other databases

Roles are shared by all databases, and the two statements work only in the one you are connected to. For the rest, Postgres gives you a number and the name of the database. Here `ben` has a table in another database:

```sql setup
CREATE ROLE ben;
CREATE DATABASE shop;
```

```sql works
\c shop
CREATE TABLE invoices (id integer PRIMARY KEY);
ALTER TABLE invoices OWNER TO ben;
\c work
```

```sql fails
DROP ROLE ben;
```

Connect to that database and do the same there, then drop the role:

```sql works
\c shop
REASSIGN OWNED BY ben TO shop_owner;
DROP OWNED BY ben;
\c work
DROP ROLE ben;
```

```sql setup hidden
DROP DATABASE shop;
```

If you only want somebody to be locked out today, you do not have to drop anything. `ALTER ROLE ada NOLOGIN` stops new connections, and you can do the rest later. Connections that are open stay open.
