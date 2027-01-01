---
title: duplicate key value violates unique constraint
description: A row with this value exists already. If it is the primary key and you did not choose the number, the sequence is behind. Both cases with the fix.
message: duplicate key value violates unique constraint "%s"
kind: data
related: could-not-create-unique-index, current-transaction-is-aborted
---
**The table already has a row with this value.** If you chose the value, such as an email address, decide what
should happen to the old row. If Postgres chose it, which is typical for an `id`, the sequence is behind and has to
be moved forward.

## The sequence is behind

This is the usual case after an import. The rows came with their own numbers, so the sequence never counted them. A restore from `pg_dump` sets the sequence too, but a CSV file does not:

```sql setup
CREATE TABLE users (id serial PRIMARY KEY, email text UNIQUE);
INSERT INTO users (id, email) VALUES (1, 'ada@example.com'), (2, 'grace@example.com');
```

```sql fails
INSERT INTO users (email) VALUES ('alan@example.com');
```

You did not give an `id`, and still `Key (id)=(1)` is taken. Compare the two:

```sql works
SELECT (SELECT max(id) FROM users) AS highest_id, last_value FROM users_id_seq;
```

Set the sequence to the highest number that is in use:

```sql works
SELECT setval(pg_get_serial_sequence('users', 'id'), (SELECT max(id) FROM users));
INSERT INTO users (email) VALUES ('alan@example.com') RETURNING id;
```

Each failed insert also uses up a number, so the error can go away after some tries. Do not wait for that: every try
until then is a customer who sees an error.

## The value is really taken

```sql fails
INSERT INTO users (email) VALUES ('ada@example.com');
```

To leave the old row as it is:

```sql works
INSERT INTO users (email) VALUES ('ada@example.com') ON CONFLICT (email) DO NOTHING;
```

`INSERT 0 0` says that nothing was added. To change the old row instead:

```sql works
INSERT INTO users (email) VALUES ('ada@example.com')
ON CONFLICT (email) DO UPDATE SET email = excluded.email
RETURNING id;
```

Do not check with a `SELECT` first and insert afterwards. Two requests at the same time both see nothing, and one of
them still gets the error. `ON CONFLICT` has no such gap.

In an app, look at the name of the constraint, not only at SQLSTATE `23505`. `users_email_key` means that the
address is taken, and `users_pkey` means that your sequence is behind. Only one of them is the user's mistake.
