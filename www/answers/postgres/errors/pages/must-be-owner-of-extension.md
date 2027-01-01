---
title: must be owner of extension pg_trgm
description: Usually one harmless line at the end of a restore that sets a comment. How to leave it out, and who may update an extension.
message: must be owner of extension %s
kind: access
related: must-be-owner-of-table, permission-denied-to-create-extension, extension-already-exists
---
**An extension belongs to the role that created it, often an administrator. In a restore, the line that fails is mostly `COMMENT ON EXTENSION`, and you can ignore
it.** Nothing but a comment is missing.

```sql setup
CREATE EXTENSION pg_trgm;
CREATE ROLE app;
GRANT CREATE ON SCHEMA public TO app;
SET ROLE app;
```

This is what `pg_dump` writes for each extension:

```sql fails
CREATE EXTENSION IF NOT EXISTS pg_trgm;
COMMENT ON EXTENSION pg_trgm IS 'text similarity measurement and index searching based on trigrams';
```

The first line passes, because the extension is there. The second needs the owner.

## Keep the restore clean

An error that you always ignore hides the next one that matters. Both `pg_dump` and `pg_restore` have the option `--no-comments`. It leaves out the comments of tables and columns too, so if you
use those, remove only this line from the file.

If the restore stops at the first error, this line stops it, and the rest of the file is not loaded. Then you cannot ignore it.

## See who owns it

```sql works
SELECT extname, extversion, pg_get_userbyid(extowner) AS owner FROM pg_extension ORDER BY extname;
```

## An update or a drop

Here the message is not harmless, because the work is not done:

```sql fails
ALTER EXTENSION pg_trgm UPDATE;
```

```sql fails
DROP EXTENSION pg_trgm;
```

Run it with the role that owns the extension. Postgres has no `ALTER EXTENSION ... OWNER TO`:

```sql works
RESET ROLE;
ALTER EXTENSION pg_trgm UPDATE;
```

So decide early which role creates the extensions, and use the same one in all databases. On a hosted database that is the administrator role that the provider gave you.
