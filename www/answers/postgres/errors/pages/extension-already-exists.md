---
title: extension "pg_trgm" already exists
description: IF NOT EXISTS skips the line, but it does not update the version or move the extension to your schema. How to do those two things.
message: extension "%s" already exists
kind: migration
related: extension-is-not-available, operator-class-does-not-exist-for-access-method, must-be-owner-of-extension
---
**The extension is switched on in this database already. Write `CREATE EXTENSION IF NOT EXISTS`, and the line is skipped.** If you wanted a newer version or another schema, skipping is not enough.

```sql setup
CREATE EXTENSION pg_trgm VERSION '1.5';
```

```sql fails
CREATE EXTENSION pg_trgm;
```

```sql works
CREATE EXTENSION IF NOT EXISTS pg_trgm;
```

## The version stays as it was

```sql works
SELECT name, installed_version, default_version FROM pg_available_extensions WHERE name = 'pg_trgm';
```

The server has files for a newer version, and the database still uses the old one. This is normal after an upgrade with `pg_upgrade`. Nobody tells you, until a function from the new version is missing:

```sql works
ALTER EXTENSION pg_trgm UPDATE;
SELECT extversion FROM pg_extension WHERE extname = 'pg_trgm';
```

`CREATE EXTENSION IF NOT EXISTS pg_trgm VERSION '1.6'` would not have done that. The version is ignored when the extension is there.

## The schema stays as well

An extension can be in a database only once. So you cannot create it a second time in another schema:

```sql setup
CREATE SCHEMA extensions;
```

```sql fails
CREATE EXTENSION pg_trgm SCHEMA extensions;
```

Move it instead:

```sql works
ALTER EXTENSION pg_trgm SET SCHEMA extensions;
SELECT extname, extnamespace::regnamespace AS schema FROM pg_extension WHERE extname = 'pg_trgm';
```

Indexes that use it follow along. Functions of your own that call `similarity()` without the schema do not, if `extensions` is not on their `search_path`. Not every extension can be moved this way.
