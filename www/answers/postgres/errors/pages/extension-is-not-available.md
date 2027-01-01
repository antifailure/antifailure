---
title: extension "postgis" is not available
description: The files of the extension are not installed on the database server. CREATE EXTENSION only switches on what is there already.
message: extension "%s" is not available
kind: migration
related: permission-denied-to-create-extension, required-extension-is-not-installed, extension-already-exists
---
**`CREATE EXTENSION` does not download anything. It switches on an extension whose files are on the server, and here they are missing.** Install the package on the machine or use an image that has it, for the same major version of
Postgres.

```sql fails
CREATE EXTENSION postgis;
```

Up to Postgres 17, `DETAIL` names the file that Postgres looked for. The number in the path is the version it belongs to.

## See what there is

```sql works
SELECT name FROM pg_available_extensions
WHERE name IN ('postgis', 'vector', 'pg_trgm', 'hstore', 'citext') ORDER BY name;
```

Leave out the `WHERE` to see all of them. If the extension is not in the list, like `postgis` and `vector` here, no SQL statement can
bring it in.

## Check the spelling

The name of the project, of the package and of the extension are often not the same. The one for `uuid` has a hyphen and needs double quotes:

```sql fails
CREATE EXTENSION uuid_ossp;
```

```sql works
CREATE EXTENSION "uuid-ossp";
```

## Install the files

- On Debian and Ubuntu, packages have the version of Postgres in the name. With two versions on one machine it is easy to install it for the wrong one.
- In a container, the official `postgres` image has only the extensions that come with Postgres itself. For others, build an image on top of it. A package that you install in a running container is gone when it is replaced.
- On a hosted database you cannot install files. Look at the list of the provider. This query shows it too.

## After an upgrade

A new major version has its own folder. The extensions that you added to the old one are not there. Install them for the new version before you move the data. Otherwise the restore fails at this line, and again at each table that uses a type of the extension.
