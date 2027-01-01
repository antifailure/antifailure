---
title: could not open file for writing
description: COPY TO writes on the database server. Check the directory and its permissions, or send the rows to your own machine.
message: could not open file "%s" for writing: %m | relative path not allowed for COPY to file
kind: query
related: permission-denied-to-copy-from-a-file, cannot-copy-from-view
---
**With `COPY ... TO 'file'`, the database server writes the file.** Use an absolute path to an existing directory
where the account running Postgres can write. For a file on the machine running psql, use `\copy` instead.

```sql setup
CREATE TABLE products (id integer, name text);
INSERT INTO products VALUES (1, 'Lamp'), (2, 'Chair');
```

A folder that exists on your laptop does not exist there:

```sql fails
COPY products TO '/home/ada/export/products.csv' (FORMAT csv);
```

A name without a full path is refused too. The server has a working folder of its own, and a file in it could damage the database:

```sql fails
COPY products TO 'products.csv' (FORMAT csv);
```

## Write it on your side

`COPY TO STDOUT` sends the rows to the client, and the client does what it wants with them:

```sql works
COPY products TO STDOUT (FORMAT csv, HEADER);
```

In `psql` the short form is `\copy products TO 'products.csv' CSV HEADER`. Here the path is a path on your machine, and it may be relative.

## Write it on the server

Choose a folder that the server user can write to. `/tmp` is the simple test:

```sql works
COPY products TO '/tmp/af_products_open.csv' (FORMAT csv, HEADER);
```

If this works and your folder does not, look at the end of the message:

- `No such file or directory`: the folder is missing. `COPY` makes the file but no folders.
- `Permission denied`: the folder is there, but the user that runs Postgres may not write in it.

An existing file with this name is overwritten, without a question.

## In a container

Then "on the server" means inside of the container. A file in `/tmp` there is not in `/tmp` of your machine, and it is gone when the container is removed. Send the rows to `STDOUT`,
or mount a folder that both can see.
