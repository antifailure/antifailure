---
title: unterminated CSV quoted field
description: A quote was opened and never closed, so COPY read the rest of the file as one value. The error is not where the message says.
message: unterminated CSV quoted field
kind: data
related: extra-data-after-last-expected-column, missing-data-for-column, unquoted-carriage-return-found-in-data
---
**A quote in the file opens a value that never ends. `COPY` reads on to the end of the file and only then notices.** The line number in the message is the last line. The
real mistake is earlier, often a measure in inches or a `"` without a partner in a text.

```sql setup
CREATE TABLE products (id integer, name text, price integer);
```

```sql fails
COPY products FROM STDIN (FORMAT csv);
1,Lamp,250
2,Screen 24",900
3,Chair,120
4,Shelf,300
\.
```

The quote is in line 2.

## Find the line

Read the file as plain lines, without looking at quotes, and count them. A line with an odd number of quotes is a candidate. The two odd signs
below are characters that no normal file contains, so each line stays whole:

```sql works
CREATE TEMP TABLE raw_lines (n integer GENERATED ALWAYS AS IDENTITY, line text);
COPY raw_lines (line) FROM STDIN (FORMAT csv, DELIMITER E'\x01', QUOTE E'\x02');
1,Lamp,250
2,Screen 24",900
3,Chair,120
4,Shelf,300
\.
SELECT n, line FROM raw_lines
WHERE (length(line) - length(replace(line, '"', ''))) % 2 = 1;
```

A value that really has a line break inside also shows up here. Then two lines belong together, and nothing is wrong with them.

## Repair the file

Inside quotes, a quote is written twice:

```sql works
COPY products FROM STDIN (FORMAT csv);
1,Lamp,250
2,"Screen 24""",900
3,Chair,120
4,Shelf,300
\.
SELECT id, name FROM products WHERE id = 2;
```

## The file has no quoting at all

Then turn the quotes off, by choosing a character that never occurs:

```sql works
COPY products FROM STDIN (FORMAT csv, QUOTE E'\x02');
5,Frame 10",40
\.
```

Only do that if no value contains the separator.

## When there is no error

Two such quotes in two different lines close each other. Then everything between them becomes one long value, and the import may succeed with rows missing. After each import, compare
the number of rows with the number of lines.
