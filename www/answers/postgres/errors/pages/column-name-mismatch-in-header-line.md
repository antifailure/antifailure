---
title: column name mismatch in header line field 2
description: HEADER MATCH found other names or another order in the file than in the table. Why that is good news, and how to load the file.
message: column name mismatch in header line field %d: got "%s", expected "%s" | wrong number of fields in header line: got %d, expected %d
kind: data
related: extra-data-after-last-expected-column, missing-data-for-column
---
**The first line of the file does not match the columns that `COPY` fills.** `HEADER MATCH` found that before a wrong value was stored. Write the columns after the table in the
order of the file.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, first_name text, last_name text);
```

```sql fails
COPY users FROM STDIN (FORMAT csv, HEADER MATCH);
id,last_name,first_name
1,Lovelace,Ada
\.
```

```sql works
COPY users (id, last_name, first_name) FROM STDIN (FORMAT csv, HEADER MATCH);
id,last_name,first_name
1,Lovelace,Ada
\.
SELECT * FROM users;
```

## What HEADER alone does

It skips the first line and does not read it. The same file goes in without an error, and the names are swapped:

```sql works
COPY users FROM STDIN (FORMAT csv, HEADER);
id,last_name,first_name
2,Hopper,Grace
\.
SELECT * FROM users WHERE id = 2;
```

So do not go back to `HEADER` to get rid of the message. `MATCH` exists from Postgres 15 on.

## Another number of columns

```sql fails
COPY users FROM STDIN (FORMAT csv, HEADER MATCH);
id,first_name
3,Alan
\.
```

Name only the ones that are there:

```sql works
COPY users (id, first_name) FROM STDIN (FORMAT csv, HEADER MATCH);
id,first_name
3,Alan
\.
```

## The names look the same

The comparison is exact. `First_Name` or a space after the comma is another name. If the first field is reported and looks right, the file may start with a byte order mark, three
invisible bytes that some programs put at the start:

```sql fails
COPY users FROM PROGRAM 'printf "\357\273\277id,first_name,last_name\n4,Edsger,Dijkstra\n"' (FORMAT csv, HEADER MATCH);
```

Remove them before the import, for example with `tail -c +4`:

```sql works
COPY users FROM PROGRAM 'printf "\357\273\277id,first_name,last_name\n4,Edsger,Dijkstra\n" | tail -c +4' (FORMAT csv, HEADER MATCH);
```
