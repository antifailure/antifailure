---
title: permission denied to COPY from a file
description: COPY with a file name reads a file on the database server, which only a few roles may do. Use \copy or STDIN for a file on your machine.
message: permission denied to COPY from a file | permission denied to COPY to a file | permission denied to COPY to or from an external program | must be superuser or have privileges of the %s role to COPY from a file | must be superuser or have privileges of the %s role to COPY to a file | must be superuser or have privileges of the %s role to COPY to or from an external program
kind: access
related: cannot-copy-from-view, could-not-open-file-for-writing, permission-denied-for-table
---
**`COPY ... FROM '/path'` opens a file on the database server, not on your machine, and your role may not do that.** Your file is most likely on your side anyway. Send it over the connection with
`\copy` in `psql`, or with `COPY ... FROM STDIN` from an app.

```sql setup
CREATE ROLE app;
CREATE TABLE products (id integer, name text);
GRANT SELECT, INSERT ON products TO app;
SET ROLE app;
```

```sql fails
COPY products FROM '/tmp/products.csv' (FORMAT csv);
```

Writing a file and starting a program are refused in the same way:

```sql fails
COPY products TO '/tmp/products.csv' (FORMAT csv);
```

```sql fails
COPY products FROM PROGRAM 'cat /tmp/products.csv' (FORMAT csv);
```

## Send the file yourself

`STDIN` means that the data comes from the client. It needs only the right to insert into the table:

```sql works
COPY products FROM STDIN (FORMAT csv);
1,Lamp
2,Chair
\.
```

`\copy products FROM 'products.csv' CSV` in `psql` does exactly this with a file from your folder. It has to stand on one line. Most database libraries have a function for the same thing, often called
copy or bulk load. On a hosted database this is usually the only way, because you have no files there.

To get data out:

```sql works
COPY products TO STDOUT (FORMAT csv);
```

## The file really is on the server

Then an administrator can give the right to the role:

```sql works
RESET ROLE;
GRANT pg_write_server_files TO app;
SET ROLE app;
COPY products TO '/tmp/af_products_export.csv' (FORMAT csv);
```

Think about it first. These roles reach every file that the server process can reach, also files of the database itself. With `pg_execute_server_program` the role
can start any program on that machine. For a normal import by an app, neither is needed.
