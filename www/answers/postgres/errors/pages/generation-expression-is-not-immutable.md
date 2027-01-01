---
title: generation expression is not immutable
description: A generated column may only use things that never change, so no clock, time zone or concat_ws. What to write instead for the usual cases.
message: generation expression is not immutable
kind: migration
related: functions-in-index-expression-must-be-marked-immutable, cannot-use-generated-column-in-column-generation-expression
---
**A generated column is computed from its row, and the same row must always give the same value.** Something in your
expression depends on a setting or the clock. The usual ones are a cast of a time to a date, `concat_ws` and `now()`.

```sql setup
CREATE TABLE users (
  id         integer PRIMARY KEY,
  first_name text,
  last_name  text,
  born_on    date,
  created_at timestamptz
);
INSERT INTO users VALUES (1, 'Ada', 'Lovelace', '1990-12-10', '2026-03-01 23:30:00+00'),
                         (2, 'Grace', NULL, '1985-12-09', '2026-03-02 08:00:00+00');
```

## Names

```sql fails
ALTER TABLE users ADD COLUMN full_name text
  GENERATED ALWAYS AS (concat_ws(' ', first_name, last_name)) STORED;
```

`concat_ws` takes values of any type, and for some types the text depends on a setting. It does not matter that yours
are texts. `||` between two texts is allowed:

```sql works
ALTER TABLE users ADD COLUMN full_name text
  GENERATED ALWAYS AS (trim(coalesce(first_name, '') || ' ' || coalesce(last_name, ''))) STORED;
SELECT id, full_name FROM users ORDER BY id;
```

Do not leave out `coalesce`. With `||`, one empty part makes the whole name empty.

## Days

```sql fails
ALTER TABLE users ADD COLUMN joined_on date
  GENERATED ALWAYS AS (created_at::date) STORED;
```

Which day it is depends on the time zone, so name one:

```sql works
ALTER TABLE users ADD COLUMN joined_on date
  GENERATED ALWAYS AS ((created_at AT TIME ZONE 'UTC')::date) STORED;
```

## Ages

```sql fails
ALTER TABLE users ADD COLUMN age integer
  GENERATED ALWAYS AS (extract(year FROM age(current_date, born_on))) STORED;
```

There is no trick for this one. A stored age would be wrong after the next birthday, because nothing writes to the row that
day. Compute it when you read:

```sql works
CREATE VIEW users_with_age AS
SELECT *, extract(year FROM age(date '2026-06-01', born_on)) AS age FROM users;
SELECT id, age FROM users_with_age ORDER BY id;
```

In your view, write `current_date` where this one has a fixed day.

Adding a `STORED` column writes every row of the table again and locks it meanwhile. On a big table, plan for that.
