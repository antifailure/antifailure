---
title: temporary file size exceeds "temp_file_limit"
description: A sort or join wrote more to disk than this role may. Find the query that spills, give it an index or memory, and only then raise the limit.
message: temporary file size exceeds "temp_file_limit" (%dkB) | temporary file size exceeds temp_file_limit (%dkB)
kind: setting
related: permission-denied-to-set-parameter, out-of-shared-memory, canceling-statement-due-to-lock-timeout
---
**A query needed more room for sorting or joining than fits into memory, wrote it to the disk, and went over the limit that somebody set.** The limit protects the disk of the server. Look at the query before you raise it.

```sql setup
CREATE TABLE events (id integer PRIMARY KEY, kind text, body text);
INSERT INTO events SELECT n, 'kind ' || n % 5, md5(n::text) FROM generate_series(1, 100000) AS n;
ANALYZE events;
SET work_mem = '256kB';
```

```sql fails
SET temp_file_limit = '2MB';
SELECT count(*) FROM (SELECT body FROM events ORDER BY body OFFSET 0) AS sorted;
```

## Sort less

If only the first rows are needed, say so. Then Postgres keeps just those in memory:

```sql works
SELECT id, body FROM events ORDER BY body LIMIT 2;
```

If all of them are needed in this order, an index brings them sorted, and nothing is written to the disk:

```sql works
CREATE INDEX ON events (body);
SELECT count(*) FROM (SELECT body FROM events ORDER BY body OFFSET 0) AS sorted;
```

A frequent reason is a join without its condition. Then two tables of a thousand rows make a million, and no limit is high enough.

## More memory for this one query

```sql works
DROP INDEX events_body_idx;
BEGIN;
SET LOCAL work_mem = '64MB';
SELECT count(*) FROM (SELECT body FROM events ORDER BY body OFFSET 0) AS sorted;
COMMIT;
```

`SET LOCAL` ends with the transaction. Do not raise `work_mem` for everybody. Each sort in each query may use that much.

## The limit itself

It counts for one server process, over all its temporary files at the same moment. The helpers of a parallel query count each for themselves. Only a superuser can change it, or a role that got the right with `GRANT SET ON PARAMETER`. -1 means no limit:

```sql works
CREATE ROLE reporting;
ALTER ROLE reporting SET temp_file_limit = '20GB';
SELECT rolname, rolconfig FROM pg_roles WHERE rolname = 'reporting';
```

This is for the next sign in of that role. A role of its own for reports is a good way out. The app keeps the small limit, and the reports have a bigger one. Without any limit, one bad query can fill the disk, and then nobody can write any more.
