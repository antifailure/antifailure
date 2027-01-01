---
title: unquoted carriage return found in data
description: The file mixes Windows and Unix line ends, or a value has a stray carriage return. How to see it and clean the file before COPY.
message: unquoted carriage return found in data | unquoted newline found in data | literal carriage return found in data | literal newline found in data
kind: data
related: unterminated-csv-quoted-field, missing-data-for-column
---
**The lines of the file do not all end in the same way.** `COPY` learns the line end from the first line and expects it everywhere. Remove the carriage returns from the
file, or put a value that contains one into quotes.

Windows ends a line with two characters, `\r\n`, and Unix with `\n`. Such a mix comes from joining two files or from an editor on another system. You cannot see it on the screen, so
the examples here build the file with `printf`:

```sql setup
CREATE TABLE products (id integer, name text);
```

```sql fails
COPY products FROM PROGRAM 'printf "1,Lamp\n2,Chair\r\n3,Shelf\n"' (FORMAT csv);
```

If the first line is the Windows one, the message is about the other character:

```sql fails
COPY products FROM PROGRAM 'printf "1,Lamp\r\n2,Chair\n3,Shelf\r\n"' (FORMAT csv);
```

A file that has `\r\n` in every line is no problem:

```sql works
COPY products FROM PROGRAM 'printf "1,Lamp\r\n2,Chair\r\n"' (FORMAT csv);
SELECT id, name, length(name) FROM products;
```

## Clean the file

`tr` removes the carriage returns. Then all lines end in the same way:

```sql works
COPY products FROM PROGRAM 'printf "3,Shelf\n4,Sofa\r\n5,Table\n" | tr -d "\r"' (FORMAT csv);
```

On your own machine you do the same with a file, `tr -d '\r' < products.csv > clean.csv`, and load it with `\copy`.

## Without FORMAT csv

The text format uses other words for it, "literal" in place of "unquoted":

```sql fails
COPY products FROM PROGRAM 'printf "6\tDoor\n7\tWindow\r\n"';
```

```sql fails
COPY products FROM PROGRAM 'printf "6\tDoor\r\n7\tWindow\n"';
```

## A line break inside a value

An address of two lines is allowed in CSV when it is in quotes:

```sql works
COPY products FROM STDIN (FORMAT csv);
8,"Two
lines"
\.
SELECT id, name FROM products WHERE id = 8;
```

If your export writes such values without quotes, no setting of `COPY` can repair that, because nobody can tell where the row ends. Export
again with quotes.
