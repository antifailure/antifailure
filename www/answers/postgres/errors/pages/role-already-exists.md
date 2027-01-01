---
title: role "app" already exists
description: Roles belong to the whole server and not to one database, so the second database finds them there. CREATE ROLE without a failure.
message: role "%s" already exists
kind: access
related: role-cannot-be-dropped-because-some-objects-depend-on-it, permission-denied-to-create-role
---
**A role with this name is on the server. Roles are shared by all databases, so it may come from another project or an
earlier run.** Check what it may do, then keep it. `CREATE ROLE` has no `IF NOT EXISTS`.

```sql setup
CREATE ROLE app NOLOGIN;
```

```sql fails
CREATE USER app PASSWORD 'change-me';
```

`CREATE USER` and `CREATE ROLE` make the same kind of thing. The only difference is that a user may sign in by default.
There is one list of names for both.

## Look before you use it

```sql works
SELECT rolname, rolcanlogin, rolsuper, rolcreatedb FROM pg_roles WHERE rolname = 'app';
```

This one cannot sign in. If you just ignored the error, the app would fail later at the first connection. Bring the role to
the state you need:

```sql works
ALTER ROLE app LOGIN PASSWORD 'change-me';
```

## In a script that may run twice

```sql works
DO $$
BEGIN
  CREATE ROLE app;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
  RAISE NOTICE 'role app is there already';
END $$;
ALTER ROLE app LOGIN;
```

Some scripts ask `pg_roles` first and create the role after that. If two of them run at the same time, both can find nothing. The block above is ready for that. The second one then gets a `unique_violation` and not the usual error, so name both. The `ALTER ROLE` after it makes the result the same in all cases.

## In a restore

`pg_dump` writes no roles. `pg_dumpall` does, and it also writes `CREATE ROLE postgres`, which exists on every server
that has the usual setup. That one error in the log of a restore is harmless. But look at the line after it: for each role there is an `ALTER ROLE`. It gives a role that is there already, also `postgres`, the attributes and the password from the file. What the old role owns and the rights that it was given stay.

Do not drop the role to make the message go away. It may own tables in a database that you do not see from here.
