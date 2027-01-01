---
title: required extension "cube" is not installed
description: This extension builds on another one. Add CASCADE and Postgres creates both, or create the other one first in the schema you want.
message: required extension "%s" is not installed
kind: migration
related: extension-is-not-available, extension-already-exists
---
**The extension needs another one, and Postgres does not create that by itself. Add `CASCADE`, and it does.** Or create the other one first. That is better when you care about its schema or version.

```sql fails
CREATE EXTENSION earthdistance;
```

```sql works
CREATE EXTENSION earthdistance CASCADE;
SELECT extname FROM pg_extension ORDER BY extname;
```

Here `CASCADE` is harmless. It only creates things. With `DROP` it is the opposite:

```sql works
DROP EXTENSION cube CASCADE;
```

The notice shows that `earthdistance` went away with it. Columns with a type from these extensions would go too, with their data.

## In a migration

Write both lines. Then the file says what the database needs, and nobody has to know the dependency:

```sql works
CREATE EXTENSION IF NOT EXISTS cube;
CREATE EXTENSION IF NOT EXISTS earthdistance;
```

Somebody without many rights may be allowed to create one of the two and not the other. Then `CASCADE` fails with a message about an extension that is not in the statement, and two lines are easier to understand.

## Look it up before

```sql works
SELECT DISTINCT name, requires FROM pg_available_extension_versions
WHERE name = 'earthdistance';
```

If the required one is not on the server either, `CASCADE` cannot help, and you get the message that the extension is not available.
