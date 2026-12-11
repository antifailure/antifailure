# fixed

A Supabase branch could not be reached from a machine with no IPv6 route.

A branch's direct database host can publish only an AAAA record, so on an IPv4
only machine every golden refresh and every migration stopped with "dial tcp
[2600:...]:5432: connect: no route to host" before touching the database. When
the direct host has no IPv4 address and the machine has no IPv6 route, the
direct connection now goes through the pooler host in session mode on port 5432,
which Supabase serves over IPv4 and which runs the same DDL and restores. Any
doubt keeps the direct string it used before. Checked against a fake API only:
no Supabase project was contacted.
