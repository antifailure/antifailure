---
title: prepared statement "s0" already exists
description: Prepared statements live in one connection. Behind a pool your code meets the connection of somebody else. Also for "does not exist".
message: prepared statement "%s" already exists | prepared statement "%s" does not exist
kind: query
related: currval-is-not-yet-defined-in-this-session, can-only-be-used-in-transaction-blocks
---
**A prepared statement belongs to one connection. If a pool gives your app another connection in between, the name is taken there, or it is missing.** Turn off prepared statements in your library, or set the pool so that an app keeps its connection.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada');
```

One app prepares a statement and gives the connection back:

```sql works
PREPARE s0 (integer) AS SELECT name FROM users WHERE id = $1;
EXECUTE s0(1);
```

The next app gets the same connection. Its library starts to count at `s0` too:

```sql fails
PREPARE s0 (integer) AS SELECT id FROM users WHERE id > $1;
```

And the first app goes on over another connection, which knows nothing of it:

```sql fails b
EXECUTE s0(1);
```

Most people never write `PREPARE`. The library does it for each query, over the protocol, and the message is the same.

## Why it comes and goes

A pool that hands out connections per transaction is the usual reason. With one user there is one connection, and everything fits. The errors start with the load. Look for these things:

- Your library has a setting to turn prepared statements off, or to use them without a name.
- Your pool has a mode in which an app keeps its connection for the whole session. That needs more connections.
- Some pools can follow prepared statements themselves. Look in the manual of yours.
- For migrations, connect to the database directly and not through the pool.

## See what a connection has

```sql works
SELECT name, statement FROM pg_prepared_statements;
```

## Clean up

If you reset a connection yourself before you give it back, this removes all of them:

```sql works
DEALLOCATE ALL;
PREPARE s0 (integer) AS SELECT id FROM users WHERE id > $1;
```

Do not put `DEALLOCATE ALL` at the start of each query to hide the problem. In a pool that hands out connections per transaction, you may remove the statements of an app that is still using them.
