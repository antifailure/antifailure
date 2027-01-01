---
title: COPY FROM not supported with row-level security
description: COPY cannot check the policies of a table for each row. Load into a helper table and use INSERT, which does check them.
message: COPY FROM not supported with row-level security
kind: access
related: policy-already-exists, permission-denied-for-table, permission-denied-to-copy-from-a-file
---
**The table has row level security, and `COPY FROM` cannot check the policies, so Postgres refuses it for your role.** Copy into a temporary table and move the rows with
`INSERT ... SELECT`. The policies are checked there.

```sql setup
CREATE ROLE app;
CREATE TABLE orders (id integer PRIMARY KEY, tenant text, total integer);
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
CREATE POLICY own_tenant ON orders USING (tenant = current_setting('app.tenant'));
GRANT SELECT, INSERT ON orders TO app;
SET app.tenant = 'north';
SET ROLE app;
```

```sql fails
COPY orders FROM STDIN (FORMAT csv);
1,north,20
\.
```

## Take the way through a helper table

```sql works
CREATE TEMP TABLE import (id integer, tenant text, total integer);
COPY import FROM STDIN (FORMAT csv);
1,north,20
2,north,35
\.
INSERT INTO orders SELECT * FROM import;
SELECT * FROM orders ORDER BY id;
```

A row for another tenant would stop the `INSERT` with an error about the policy. That is what you want: the file is wrong, or somebody tries to write into the data of others.

The other direction is allowed. `COPY TO` gives only the rows that the role may see:

```sql works
COPY orders TO STDOUT (FORMAT csv);
```

## Why it worked in the test

A superuser, the owner of the table and a role with `BYPASSRLS` are above the policies. For them `COPY FROM` works as always. Only `FORCE ROW LEVEL SECURITY` on the table holds the owner back as well:

```sql works
RESET ROLE;
COPY orders FROM STDIN (FORMAT csv);
3,south,50
\.
```

This row belongs to another tenant, and nothing asked about it. So for an import by an administrator, check the column yourself before you load the file.

Do not give `BYPASSRLS` to the role of your app to solve this. It is valid for every table and every query of that role, not only for the import.
