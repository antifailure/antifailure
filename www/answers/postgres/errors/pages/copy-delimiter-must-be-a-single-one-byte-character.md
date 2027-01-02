---
title: COPY delimiter must be a single one-byte character
description: DELIMITER '\t' is a backslash and a t, two characters. How to write a tab, and what to do with a separator of two characters.
message: COPY delimiter must be a single one-byte character
kind: data
related: missing-data-for-column, extra-data-after-last-expected-column
---
**A COPY separator must fit in one byte.** With the default string settings, `'\t'` is two bytes: a backslash and a t.
Write `E'\t'` for one tab. A single character such as é also fails in UTF-8 because it takes two bytes.

```sql setup
CREATE TABLE products (sku text, name text, price integer);
```

```sql fails
COPY products FROM STDIN (FORMAT csv, DELIMITER '\t');
A1	Lamp	250
\.
```

```sql works
SELECT length('\t') AS without_e, length(E'\t') AS with_e;
```

```sql works
COPY products FROM PROGRAM 'printf "A1\tLamp\t250\n"' (FORMAT csv, DELIMITER E'\t');
SELECT * FROM products;
```

Without `FORMAT csv` you do not need the option at all, because the text format uses a tab by default. But that format reads a backslash in the data as the start
of a special character, and it does not know quotes. For a file from a spreadsheet, keep `csv`.

## A separator of two characters

Files with `||` or `~|~` cannot be read directly:

```sql fails
COPY products FROM STDIN (DELIMITER '||');
A2||Chair||120
\.
```

Load each line as one text and cut it in Postgres. `E'\x01'` stands for a character that no normal file contains, so nothing is cut too early:

```sql works
CREATE TEMP TABLE raw_lines (line text);
COPY raw_lines FROM STDIN (FORMAT csv, DELIMITER E'\x01', QUOTE E'\x02');
A2||Chair||120
A3||Shelf, small||300
\.
INSERT INTO products
SELECT split_part(line, '||', 1), split_part(line, '||', 2), split_part(line, '||', 3)::integer
FROM raw_lines;
SELECT * FROM products ORDER BY sku;
```

## One character is still too much

"One byte" excludes letters and signs outside of plain English text. A `§` is one character, but two bytes in UTF-8:

```sql fails
COPY products FROM STDIN (FORMAT csv, DELIMITER '§');
A4§Sofa§1500
\.
```

The way with `split_part` works for that too.
