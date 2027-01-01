---
title: argument of LIMIT must not contain variables
description: LIMIT needs one number for the whole result, not a column that differs in each row. How to take a different number of rows for each group.
message: argument of %s must not contain variables
kind: query
related: limit-comma-syntax-is-not-supported, invalid-reference-to-from-clause-entry, window-functions-are-not-allowed-in-where
---
**`LIMIT` is one number for the whole result, so it cannot come from a column of the same query.** For a number that differs from
row to row, put the limited query into a `LATERAL` join. There the column comes from outside, and that is allowed.

```sql setup
CREATE TABLE rooms (name text PRIMARY KEY, seats integer);
CREATE TABLE guests (id integer PRIMARY KEY, room text);
INSERT INTO rooms VALUES ('blue', 2), ('red', 1);
INSERT INTO guests VALUES (1, 'blue'), (2, 'blue'), (3, 'blue'), (4, 'red'), (5, 'red');
```

Each room can only take as many guests as it has seats. The first ones get in:

```sql fails
SELECT rooms.name, guests.id
FROM rooms JOIN guests ON guests.room = rooms.name
ORDER BY guests.id LIMIT rooms.seats;
```

Which `seats` should count, the 2 or the 1? With `LATERAL`, the inner query is for one room at a time:

```sql works
SELECT rooms.name, first_guests.id
FROM rooms
CROSS JOIN LATERAL (
  SELECT id FROM guests WHERE room = rooms.name ORDER BY id LIMIT rooms.seats
) AS first_guests
ORDER BY rooms.name, first_guests.id;
```

## With a number for each row

The same result, but all guests are read and counted first:

```sql works
SELECT name, id FROM (
  SELECT rooms.name, guests.id, rooms.seats, row_number() OVER (PARTITION BY rooms.name ORDER BY guests.id) AS place
  FROM rooms JOIN guests ON guests.room = rooms.name
) AS numbered
WHERE place <= seats ORDER BY name, id;
```

With an index on `guests (room, id)`, the first form only reads the rows that it needs.

## One number from a table

If the number is a setting and the same for all rows, a subquery is fine:

```sql works
SELECT id FROM guests ORDER BY id LIMIT (SELECT max(seats) FROM rooms);
```

A `NULL` there means no limit at all, so an empty settings table gives you every row.

## In a function

Look at the names. In a function with `LANGUAGE sql`, a parameter that is called like a column is read as the column. Give it another name, or write the
name of the function in front, as in `LIMIT my_function.n`. PL/pgSQL says that the name is ambiguous, unless it was told to prefer the column.
`OFFSET` has the same rule as `LIMIT`, and its own name is in the message then.
