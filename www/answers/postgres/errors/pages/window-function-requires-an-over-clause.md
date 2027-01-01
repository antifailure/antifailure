---
title: window function row_number requires an OVER clause
description: row_number, rank, lag and lead need OVER to know which rows belong together and in which order. The usual forms, and an order that is not random.
message: window function %s requires an OVER clause
kind: query
related: window-functions-are-not-allowed-in-where, distinct-is-not-implemented-for-window-functions, within-group-is-required
---
**`row_number`, `rank`, `lag` and the others only make sense in a list, so you must say which list. Add `OVER (ORDER BY
...)`.** With `PARTITION BY` the counting starts again for each group.

```sql setup
CREATE TABLE players (name text, team text, points integer);
INSERT INTO players VALUES ('Ada', 'red', 12), ('Grace', 'red', 20), ('Alan', 'blue', 15), ('Barbara', 'blue', 15);
```

```sql fails
SELECT row_number(), name FROM players ORDER BY points DESC;
```

The `ORDER BY` at the end sorts the result. The function does not use it. It needs its own:

```sql works
SELECT row_number() OVER (ORDER BY points DESC, name) AS place, name FROM players ORDER BY place;
```

`name` is there for a reason. Alan and Barbara have the same points, and without a second column to sort by, Postgres may
give them their places in one way today and in another way tomorrow.

## An empty OVER

`OVER ()` also stops the error, and it is a common wrong fix. The numbers then follow the order in which the rows happen to
be read:

```sql works
SELECT row_number() OVER () AS number, name FROM players ORDER BY points DESC, name;
```

Grace has the most points and got number 2. The list is sorted, and the numbers are not.

## One list for each team

```sql works
SELECT team, rank() OVER (PARTITION BY team ORDER BY points DESC) AS place, name
FROM players ORDER BY team, place, name;
```

`rank` gives equal points the same place. `row_number` never does.

## sum and count do not complain

They work with and without `OVER`, and mean different things. Without it, they make one row out of all. If you forget
`OVER` there, you get no error or another one about `GROUP BY`.
