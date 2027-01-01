---
title: schema "billing" does not exist
description: You create something in a schema that this database does not have. Why it works on your machine, and how to add the schema safely.
message: schema "%s" does not exist
kind: migration
related: no-schema-has-been-selected-to-create-in, relation-already-exists
---
**This database has no schema with this name. Create it before the first statement that uses it.** A schema belongs to one
database, so having it on your machine or in another database on the same server does not help.

```sql fails
CREATE TABLE billing.invoices (id integer PRIMARY KEY);
```

```sql works
CREATE SCHEMA IF NOT EXISTS billing;
CREATE TABLE billing.invoices (id integer PRIMARY KEY);
```

Put this line into a migration, not into a setup script that only runs on new machines.

## Look at which schemas there are

```sql works
SELECT nspname, pg_get_userbyid(nspowner) AS owner
FROM pg_namespace WHERE nspname !~ '^pg_' ORDER BY nspname;
```

If yours is missing, you may be in the wrong database. Check that too:

```sql works
SELECT current_database();
```

## Capital letters

A tool that puts names in quotes makes a schema with a capital letter. Your own SQL without quotes looks for the small
one:

```sql setup
CREATE SCHEMA "Reports";
```

```sql fails
CREATE TABLE Reports.monthly (id integer);
```

```sql works
CREATE TABLE "Reports".monthly (id integer);
```

You need the quotes each time, so rename the schema if you can: `ALTER SCHEMA "Reports" RENAME TO reports`.

## After a restore

`pg_dump --table` writes the table and not its schema. If you restore such a file into an empty database, each
`CREATE TABLE` in it stops with this message. Create the schema first and run the restore again.

`DROP SCHEMA IF EXISTS` avoids the message when you clean up. Be careful with `CASCADE` there: it removes all tables in the
schema with their rows.
