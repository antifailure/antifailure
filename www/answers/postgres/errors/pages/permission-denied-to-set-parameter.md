---
title: permission denied to set parameter "log_statement"
description: Only a superuser may change this setting, and dumps or migrations try it as a normal role. How to see who may, and how to grant one setting.
message: permission denied to set parameter "%s"
kind: access
related: parameter-cannot-be-changed-without-restarting-the-server, unrecognized-configuration-parameter, permission-denied-for-table
---
**This setting is reserved for superusers, and your role is none.** Often the line can go. If you do need it, a superuser can grant the right for exactly this one setting.

```sql setup
CREATE ROLE app;
```

```sql fails
SET ROLE app;
SET log_statement = 'all';
```

## Who may change what

`superuser` marks the settings that need the right. `user` marks those that everybody may set for themselves:

```sql works
RESET ROLE;
SELECT name, context FROM pg_settings
WHERE name IN ('log_statement', 'session_replication_role', 'statement_timeout', 'work_mem') ORDER BY name;
```

## Grant one setting

```sql works
GRANT SET ON PARAMETER log_statement TO app;
SET ROLE app;
SET log_statement = 'all';
SHOW log_statement;
```

This exists since Postgres 15. On a server that somebody runs for you, you are mostly not a superuser yourself. There, look for the setting in the console of the provider.

## session_replication_role

Scripts that load data set this to `replica`, because then triggers and foreign keys are not checked:

```sql fails
SET session_replication_role = replica;
```

Think before you ask for this right. Rows that point at nothing are not found later either. Better, load the tables in the right order, or put the check off with a [deferred foreign key](/answers/postgres/errors/insert-or-update-violates-foreign-key-constraint).

## In a restore

A dump may set such values in its first lines or in a function. If the restore goes on after the message, the data is there, and only the setting is missing. If your tool stops at the first error, take the line out of the file.

Do not make the role of your app a superuser because of one setting. It could then read every file of the server and pass every policy.

```sql setup hidden
RESET ROLE;
REVOKE SET ON PARAMETER log_statement FROM app;
```
