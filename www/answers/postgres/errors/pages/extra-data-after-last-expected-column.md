---
title: extra data after last expected column
description: A line of the file has more fields than the table or the column list of COPY. Extra columns, a comma inside a value, or a wrong separator.
message: extra data after last expected column
kind: data
related: missing-data-for-column, unterminated-csv-quoted-field, column-name-mismatch-in-header-line
---
**The line that `CONTEXT` names has more fields than `COPY` has columns to fill.** Either the file really has more columns, or a value contains
the separator and is not in quotes. Look at that line in the file first.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, price integer);
```

## A value with a comma

```sql fails
COPY products FROM STDIN (FORMAT csv);
1,Lamp,250
2,Table, round,900
3,Chair,120
\.
```

Line 1 was fine, and still it is not in the table. `COPY` takes the whole file or nothing:

```sql works
SELECT count(*) FROM products;
```

In CSV, such a value needs quotes. Repair the program that writes the file, not only this line:

```sql works
COPY products FROM STDIN (FORMAT csv);
1,Lamp,250
2,"Table, round",900
3,Chair,120
\.
```

If you write the file yourself, use a CSV library and do not join the values with commas.

## The file has more columns

`COPY` has no way to skip a column of the file. Load everything into a helper table, and take what you need:

```sql works
CREATE TEMP TABLE import (id integer, name text, price integer, supplier text);
COPY import FROM STDIN (FORMAT csv);
4,Sofa,1500,North
5,Shelf,300,South
\.
INSERT INTO products SELECT id, name, price FROM import;
SELECT id, name, price FROM products ORDER BY id;
```

## A separator at the end of each line

Some programs end every line with one more comma. For `COPY` that is a further, empty field. A helper table with one more column solves that as well.

## Fewer columns in your list

If you name columns after the table, they have to be as many as there are fields in the file, and in the order of the file. The names in the first line do not help, because `HEADER` only skips that line. `HEADER MATCH` compares the names and stops when they differ, but it does not sort the columns for you.
