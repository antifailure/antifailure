---
title: invalid input syntax for type inet: "203.0.113.7:51234"
description: Postgres wants a single address without a port. How to clean a value from a proxy header, and why cidr refuses an address that inet accepts.
message: invalid input syntax for type inet: "%s" | invalid input syntax for type cidr: "%s" | invalid cidr value: "%s"
kind: data
related: invalid-input-syntax-for-type-integer, invalid-input-syntax-for-type-uuid
---
**The text is not one plain IP address. Often there is a port behind it, or a list of several addresses from a proxy.** Take the one address out before you save it, and save `null` when there is none.

```sql setup
CREATE TABLE visits (id integer PRIMARY KEY, ip inet);
```

```sql fails
INSERT INTO visits VALUES (1, '203.0.113.7:51234');
```

```sql works
INSERT INTO visits VALUES (1, split_part('203.0.113.7:51234', ':', 1)::inet) RETURNING ip;
```

This is only right for the short kind of address. The long kind, IPv6, has colons itself, so let your web framework separate address and port.

## A list from a proxy

The header `X-Forwarded-For` holds all stations of the way, with commas between them:

```sql fails
INSERT INTO visits VALUES (2, '203.0.113.7, 198.51.100.2');
```

```sql works
INSERT INTO visits VALUES (2, trim(split_part('203.0.113.7, 198.51.100.2', ',', 1))::inet) RETURNING ip;
```

A visitor can write anything into this header. So the first entry is good enough for statistics, but not for a rule about who may come in.

## Names are not addresses

```sql fails
INSERT INTO visits VALUES (3, 'localhost');
```

Postgres does not look names up. The address would be `127.0.0.1` or `::1`.

## inet or cidr

`cidr` is for networks. If there is anything behind the part of the network, it refuses the value:

```sql fails
SELECT '203.0.113.7/24'::cidr;
```

```sql works
SELECT '203.0.113.7/24'::inet AS address, '203.0.113.7/24'::inet::cidr AS network, network('203.0.113.7/24') AS also_network;
```

A cast from `inet` cuts the rest off, and text does not get that help. For the question whether an address lies in a network, there is an operator:

```sql works
SELECT id FROM visits WHERE ip << '203.0.113.0/24' ORDER BY id;
```
