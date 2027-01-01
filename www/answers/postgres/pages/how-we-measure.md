---
title: How we measure Postgres schema changes
description: The server, the table, the two sessions that read and write meanwhile, and the script you can run yourself. Also what our numbers cannot tell you.
change: How we measure
---
**Every number in these pages comes from a run of one script, which you can run too.** The SQL on a page is
the SQL that was measured. When we change a statement, the page cannot be built until it is measured again.

## The setup

- The official `postgres` Docker images, versions 15 to 19, one at a time.
- Four processor cores of an Azure D16ps v6 machine, which has Arm processors.
- `shared_buffers` 2 GB, `max_wal_size` 8 GB and `autovacuum` off. Everything else is the default.
- The database is in memory and not on a disk, except where a page says so.
- A table `orders` with 10 million rows and 10 columns, a primary key and one more index, and a table
  `customers` with 1 million rows. We also measure with a tenth of that.

## One measurement

1. We make a fresh copy of the database, so no run sees what an earlier one left behind.
2. One session reads a random order, over and over. A second one updates a random order, over and over.
3. A third session runs the change. `psql` tells us how long it took.
4. We write down the longest time that one read and one write had to wait.
5. We do this three times and take the middle one. A change that takes more than a minute runs once.

In one more run, without the other sessions, we look at the locks in `pg_locks`. We compare the files of
the table before and after, which shows whether it was written again. And we count the bytes of log.

"Under 5 ms" means that we could not tell the wait from a normal query.

## What the numbers cannot tell you

- **Your time.** We ran all changes once more on a disk, an Azure Premium SSD, with 1 million rows. Those
  that write the table again took 1.5 to 1.9 times as long. Those that only read it took about the same, because
  the table was still in the memory of the machine. If yours is too big for that, they take longer as well.
  Your rows may be wider, and you may have more indexes. Use the numbers to compare two ways, not
  to plan a maintenance window.
- **Your queue.** Our reads and writes are short. If a query on your table runs for a minute, even an
  instant change waits for that minute, and later queries wait behind it. Set a `lock_timeout`.
- **Your replicas.** We had none. The column "Log written" shows how much they would have to replay.

## Run it yourself

You need Docker and Node. The script and the SQL are in
[www/answers/postgres](https://github.com/antifailure/antifailure/tree/main/www/answers/postgres).

```sh
node www/answers/postgres/measure.mjs --versions 18 --rows 1000000 --only not-null-direct,not-null-check-first
```

It prints each step with its time, and the longest wait of a read and of a write.

If you find a number that is wrong, open an issue. To try a change on a copy of your own data, see
[what a run of Antifailure measures](/docs/concepts/insights).
