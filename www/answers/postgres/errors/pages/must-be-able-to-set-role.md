---
title: must be able to SET ROLE "app_owner"
description: You want to give a table or schema to a role that you are not a member of. How to grant the membership, and why the text differs on Postgres 15.
message: must be able to SET ROLE "%s" | must be member of role "%s"
kind: access
related: permission-denied-for-schema, permission-denied-for-table, role-does-not-exist
---
**To give something to another role, you must be allowed to act as that role, and you are not.** Let somebody with the right run `GRANT app_owner TO you`, and try again. A superuser does not need it.

```sql setup
CREATE ROLE app_owner;
CREATE ROLE deploy;
GRANT CREATE ON SCHEMA public TO app_owner, deploy;
SET ROLE deploy;
CREATE TABLE orders (id integer);
```

```sql fails
ALTER TABLE orders OWNER TO app_owner;
```

```sql works
RESET ROLE;
GRANT app_owner TO deploy;
SET ROLE deploy;
ALTER TABLE orders OWNER TO app_owner;
SELECT tableowner FROM pg_tables WHERE tablename = 'orders';
```

The new owner also needs `CREATE` on the schema. That is why the setup above grants it to both. Without it, the next message is `permission denied for schema public`.

## Where it comes up

- A restore. The dump has a line with `OWNER TO` for each table, and the role that restores is not a superuser. `pg_restore --no-owner` leaves those lines out, and everything belongs to the role that runs it.
- `CREATE SCHEMA ... AUTHORIZATION` and `CREATE DATABASE ... OWNER`, which give the new thing away at once.
- A server that a provider runs for you, where the first user is powerful, but no superuser.

## You made the role yourself and still cannot

Since Postgres 16, being allowed to create roles is not the same as being allowed to act as them. Whoever made a role may grant it, also to themselves:

```sql works from=16
RESET ROLE;
CREATE ROLE admin CREATEROLE;
SET ROLE admin;
CREATE ROLE new_owner;
GRANT new_owner TO admin;
SET ROLE new_owner;
SELECT current_user;
```

## Look at the memberships

From Postgres 16 on, a membership can also be given `WITH SET FALSE`, and then the message stays. The column `set_option` of `pg_auth_members` shows it.

```sql works
RESET ROLE;
SELECT pg_get_userbyid(member) AS member, pg_get_userbyid(roleid) AS of_role FROM pg_auth_members
WHERE pg_get_userbyid(member) = 'deploy';
```
