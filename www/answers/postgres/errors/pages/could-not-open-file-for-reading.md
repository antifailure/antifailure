---
title: could not open file "/home/ada/users.csv" for reading: No such file or directory
description: COPY looks for the file on the database server, not on your computer. Use \copy in psql, and what to do about permission denied on the server.
message: could not open file "%s" for reading: %s
kind: data
related: invalid-byte-sequence-for-encoding-utf8, invalid-input-syntax-for-type-integer, permission-denied-for-table
---
**With `COPY ... FROM 'file'`, the database server opens the file.** Check the path on that machine. If the CSV is on
the machine running psql instead, use `\copy` so psql reads the file and sends the rows to Postgres.

```sql setup
CREATE TABLE users (id integer, name text);
```

```sql fails
COPY users FROM '/home/ada/users.csv' WITH (FORMAT csv);
```

```sql setup
\! printf '1,Ada\n2,Grace\n' > /tmp/users.csv
```

```sql works
\copy users FROM '/tmp/users.csv' WITH (FORMAT csv)
SELECT * FROM users;
```

`\copy` is a command of psql and has to stand on one line. It needs no semicolon. It is not SQL, so an app cannot send it to the server.

## In an app

Use `COPY users FROM STDIN` and send the lines through the connection. Most drivers have a function for it. It works from everywhere and needs no special right, while `COPY` with a file name on the server is only for superusers and members of `pg_read_server_files`.

## A container is another computer

If Postgres runs in a container, it sees only the disk of the container. The path on your machine means nothing there, even if both are the same box. Copy the file into it, share the folder, or use `\copy` from outside.

## The file is there, and the end says "Permission denied"

Then the server found it and may not read it. It runs as its own user of the system, often `postgres`, and this user has no access to your home folder:

```sql setup
\! printf '3,Alan\n' > /tmp/private.csv && chmod 600 /tmp/private.csv
```

```sql fails
COPY users FROM '/tmp/private.csv' WITH (FORMAT csv);
```

Do not open your home folder to everybody. `\copy` runs as you, and you may read your own files:

```sql works
\copy users FROM '/tmp/private.csv' WITH (FORMAT csv)
```
