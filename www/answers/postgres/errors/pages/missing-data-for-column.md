---
title: missing data for column "name"
description: COPY found fewer fields in a line than it needs. Usually the separator is wrong, a line is empty, or the file has fewer columns.
message: missing data for column "%s"
kind: data
related: extra-data-after-last-expected-column, copy-delimiter-must-be-a-single-one-byte-character, unterminated-csv-quoted-field
---
**The line has fewer fields than `COPY` has columns to fill.** If it is line 1, the separator is probably wrong, and the whole line was read as one
value. If it is a later line, look at that line in the file.

```sql setup
CREATE TABLE products (sku text PRIMARY KEY, name text, price integer);
```

## A CSV file without FORMAT csv

`COPY` expects tabs between the values when you say nothing. A comma is then a normal letter:

```sql fails
COPY products FROM STDIN;
A1,Lamp,250
\.
```

`CONTEXT` shows the complete line, and that is the sign. Say what kind of file it is:

```sql works
COPY products FROM STDIN (FORMAT csv);
A1,Lamp,250
\.
```

The same happens with a file that uses semicolons, as spreadsheets in many countries write it:

```sql fails
COPY products FROM STDIN (FORMAT csv);
A2;Chair;120
\.
```

```sql works
COPY products FROM STDIN (FORMAT csv, DELIMITER ';');
A2;Chair;120
\.
```

## The file has fewer columns

Name the columns that the file has. The others get their default:

```sql fails
COPY products FROM STDIN (FORMAT csv);
A3,Shelf
\.
```

```sql works
COPY products (sku, name) FROM STDIN (FORMAT csv);
A3,Shelf
\.
SELECT * FROM products ORDER BY sku;
```

## An empty line

A blank line in the middle or at the end of the file counts as a row with one empty field:

```sql fails
COPY products FROM STDIN (FORMAT csv);
A4,Sofa,1500

\.
```

Remove blank lines before the import. If the file is on the server, `COPY` can do it on the way:

```sql works
COPY products FROM PROGRAM 'printf "A4,Sofa,1500\n\n" | grep -v "^$"' (FORMAT csv);
```

`FROM PROGRAM` runs on the server and needs special rights. On your own machine, clean the file with the same `grep` and
load it with `\copy`.
