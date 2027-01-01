---
title: permission denied to create role
description: The role needs CREATEROLE, and since Postgres 16 that only covers the roles it made itself. How to give the right for other roles.
message: permission denied to create role | permission denied to alter role | permission denied to grant role "%s"
kind: access
related: role-already-exists, role-cannot-be-dropped-because-some-objects-depend-on-it, permission-denied-to-create-database
---
**To create roles, yours needs the attribute `CREATEROLE`.** To change or hand out a role that somebody else made, Postgres 16 and later also want the `ADMIN` option on that role. A superuser can give you both.

```sql setup
CREATE ROLE manager;
CREATE ROLE reporting;
SET ROLE manager;
```

```sql fails
CREATE ROLE app;
```

```sql works
RESET ROLE;
ALTER ROLE manager CREATEROLE;
SET ROLE manager;
CREATE ROLE app;
```

## After the change to Postgres 16

A role with `CREATEROLE` used to rule over all roles that are not superusers. Now it has the say only over those that it created. `reporting` was made by somebody else:

```sql fails from=16
GRANT reporting TO app;
```

```sql fails from=16
ALTER ROLE reporting CONNECTION LIMIT 5;
```

On Postgres 15 both of them still work:

```sql works to=15
GRANT reporting TO app;
ALTER ROLE reporting CONNECTION LIMIT 5;
```

So a setup script that ran for years stops after the upgrade. Give the manager the role with `ADMIN OPTION`:

```sql works
RESET ROLE;
GRANT reporting TO manager WITH ADMIN OPTION;
SET ROLE manager;
GRANT reporting TO app;
ALTER ROLE reporting CONNECTION LIMIT 5;
```

See who may hand out which role:

```sql works
SELECT roleid::regrole AS role, member::regrole AS member, admin_option
FROM pg_auth_members WHERE roleid::regrole::text NOT LIKE 'pg_%' ORDER BY 1, 2, 3;
```

## CREATEROLE does not include the rest

A role can pass on only what it has. This manager may not create databases, so from Postgres 16 on it cannot make a role that may:

```sql fails from=16
CREATE ROLE builder CREATEDB;
```

On Postgres 15 it can:

```sql works to=15
CREATE ROLE builder CREATEDB;
```

That was a way to get more rights than you were given. If you still use that version, treat `CREATEROLE` as nearly as strong as a superuser.
