# Benchmarks

## How long does a local Postgres copy take?

On this machine, making a new database from a **1.43 GiB template**
took **3.879 to 6.544 seconds**. Building that template took **14.181 to
20.125 seconds**. Each range includes the fastest and slowest times across
three runs, with two copies made from each template.

| Rows | Source size | Build template (3 times) | Make one copy (6 times) |
| --- | --- | --- | --- |
| 1,000 | 7.9 MiB | 527 to 621 ms | 121 to 150 ms |
| 1,000,000 | 357.1 MiB | 6.199 to 7.300 s | 0.841 to 1.775 s |
| 4,000,000 | 1.43 GiB | 14.181 to 20.125 s | 3.879 to 6.544 s |

These are database times, **not** the time to start an app or copy a
production system. The test uses made-up data. It does not mask data,
scan for personal information, start services or contact a hosted database.

### Run it yourself

From the repository root with Go 1.26.12 and Docker running Linux containers:

```sh
bash benchmarks/copy.sh
```

Allow about 10 GiB of free disk space. For a smaller run, use
`AF_BENCHMARK_ROWS=1000,100000 bash benchmarks/copy.sh`. The [script](copy.sh)
builds the [test](../engine/internal/db/pgurl/benchmark_test.go) and runs it
inside a fresh Postgres 17 container with no external network or exposed
ports. It ignores your database settings, writes a dated report in this
folder on success and removes the container on exit.

### What the clock measures

1. **Build template** (called a golden in Antifailure): the `pgurl` provider
   creates a database, copies the source with `pg_dump` and `pg_restore`,
   then makes it a reusable template. You pay this cost once per refresh.
2. **First and second copies** (branches): each call creates a separate
   database from that template on the same server. Postgres copies files.
   The second call may benefit from files already in memory.

The test creates one accounts table with a primary key, an email index,
and repeated text in the address and note fields. It times only the provider
calls. It checks that the copies have different names and counts the rows in
both after the timers stop. Creating the sample data and removing the
databases are not timed.

### January 1, 2027 runs

We ran the command three times in sequence on one Linux x86-64 VM with
two logical CPUs and 7.7 GiB of memory. These runs used Postgres 17.12 on
Debian. The script now starts Postgres 17.11 on Alpine. Each run used a new container
and the same three sizes, smallest first. We did not clear the host's
file cache. Disk speed, other work on the machine and how well the data
compresses can all change the result. Use your own measurements for planning.

All timings: [run 1](2027-01-01-030738.579464353-pgurl.md), [run 2](2027-01-01-030836.851861019-pgurl.md), [run 3](2027-01-01-030944.040355334-pgurl.md).

## Earlier database measurements (September 2026)

The older `pgurl` results below came from a different machine. They also
time a dump and restore without masking or a privacy scan. The old reports
use GB and MB for GiB and MiB. Do not use them to infer a speedup.

| Provider | Copy on write | First golden, per GB | Branch, 8 MB | Branch, 1.43 GB | Runs |
| --- | --- | --- | --- | --- | --- |
| `pgurl` | no | 55 s to 169 s | 0.2 s | 25 s to 110 s | `2026-09-07-0941`, `2026-09-07-1002` |
| `aurora` | unproven | not measured yet, L2.2 | | | |
| `rds` | unproven | unmeasured by the benchmark; one live restore took 5 minutes 4 seconds at 20 GB | | | |
| `cloudsql` | unproven | not measured yet, L2.4 | | | |
| `azurepg` | unproven | 420.3 s fixed cost at one row, not a rate | 518.3 s at one row, including the first backup wait | not measured | `2026-09-13-azurepg-live` |
| `alloydb` | unproven | not measured yet, L2.6 | | | |
| `xata` | unproven | not measured yet, no account | | | |

A blank means we have no measurement. “Unproven” means we could not
confirm whether a provider shares storage between copies. A local test
that imitates a cloud service cannot tell us how the real service stores
data. The [provider tests](../engine/conformance/claim_test.go) check this
column against the [recorded results](../engine/conformance/ledger.go).

## Events in the twin

The number the second datastore exists for, and it was **zero**. An
environment held one golden and it was Postgres, so a manifest could declare a
ClickHouse and the environment started an empty container: for an analytics
product that is the twin holding the metadata and none of the data, and every
chart in it drew nothing.

| | Events in the environment's ClickHouse | Refresh | Branch | Runs |
| --- | --- | --- | --- | --- |
| Before | 0 | | | |
| After | 1,000,000 | 1m 24s to 1m 53s | 35 ms to 48 ms | `2026-09-07-1611`, `2026-09-07-1613` |

The before figure is measured rather than asserted: it is a ClickHouse started
from the image a manifest declares, with the tables its migrations would create
and nothing in them.

The refresh is paid once and the branch is paid per environment, the same split
the database providers have. A range rather than a figure for the same reason
the `pgurl` rows carry one: the two runs are the same commit against the same
server two minutes apart, at load averages of 25.7 and 18.3 on an eight core
laptop.

**The branch time does not move with the data.** Three rows and a million rows
branch in tens of milliseconds either way, and the two runs disagree about
which of them was faster: 69 ms against 35 ms in the first, 14 ms against 48 ms
in the second. A branch attaches the golden's partitions and ClickHouse
hardlinks them, so what is being timed is metadata. The provider still declares
copy on write FALSE, because a multi disk storage policy copies the parts
instead and nothing on the client side can see which one a server has. The
measurement is published here instead of promised in a capability.

`AF_BENCHMARK_EVENTS` sets the row count, so a customer's own number is one
command away.

## Cross store join keys

A different question again, and the only figure here that is not a time. An
environment holds more than one store and the same person is usually in several
of them, joined on an identifier that is in both. **Of the identifiers that
appear in more than one store, how many mask to the same value in all of them?**

| Stores | Candidate join keys | Verified identical | Share | Run |
| --- | --- | --- | --- | --- |
| Postgres and ClickHouse | 6 | 6 | 100% | `2026-09-07-1307` |

Anything below 100 percent is a bug rather than a slower number. A join key that
masks to two different values is a join that returns nothing, and a join key
masked in one store and copied in the other is also a leak. That is what makes
this worth quoting: it is a figure that can only be said out loud when it is
perfect, and the same run publishes what it was before the dialect boundary
existed, which was 3 of 6.

A report that found nothing to compare is not a pass either, and the harness
refuses one.

## The share of production a twin holds

The denominator, and the only figure here that is supposed to be tiny.
**Of the rows production holds, how many are in the twin, per table?**

| Environment | This twin | Production | Share | Run |
| --- | --- | --- | --- | --- |
| The analytics twin in `engine/internal/fidelity/testdata` | 184,000 | 6,445,324,600 | 0.0028% | `2026-09-07` |

Until this number existed the fidelity report said `reproduced` for that
environment and had nothing to compare it against, so a golden built from a
staging database with two hundred rows in it scored exactly like a full copy of
a production holding four billion. The same run publishes what the report said
before, recorded from the instrument at `d02fc3de` rather than recomputed: 9 of
10 components, 90 percent. With the profile it is 8 of 10, 80 percent, and the
component that moved says why.

A low share is not a failure of the twin. It is the fact somebody needs before
quoting a lock timing taken against it, which is why the same sentence carries
"a timing measured against this branch is a lower bound and not a prediction".

Run `af volume record` against your own database and the table is yours. It
reads no row: every figure comes from `pg_class`, `pg_stats` and the partition
catalogs, so a read only role on a replica is enough.

## The share of production's traffic a load run sends

The other denominator, and the one that decides whether a green load run means
anything. **Of the requests production served, how many go to a route this run
actually sends?**

| Environment | Routes sent | Routes production served | Requests covered | Run |
| --- | --- | --- | --- | --- |
| The analytics twin in `engine/internal/fidelity/testdata` | 4 | 14 | 0.41% | `2026-09-08` |

Measured on this repository on 2026-09-06, which is the failure the number
exists for. A migration was made to hold `ACCESS EXCLUSIVE` on `events` and its
partitions, `pg_locks` confirmed nine relations locked at once for the whole
window, and `af load smoke` ran straight through it reporting **0.0 percent
failed, with p95 improving from 41ms to 17ms**. None of the four hand written
`safe_routes` in this repository's own manifest reads that table. It was not a
weak result. It was a green one.

The instrument was worse than silent about it. Any shape a source produced was
reported `reproduced`, so four routes somebody wrote from memory carried the
same verdict as a mix read from a week of production telemetry. The same run
publishes what the report said before, recorded from the instrument at
`bfa35d94` rather than recomputed.

**The production side of this table is a written fixture**, at the shape and
scale of an analytics product's week, and it is not a recording of any real
production. No traffic profile of a real production is committed here. What is
real is the instrument: `af traffic record` produces exactly that document from
an OpenTelemetry export or an access log, a test holds the fixture to the
recorder's own output, and the arithmetic is the arithmetic a customer's export
gets.

**And on this repository's own manifest the honest answer is that the number
cannot be measured at all.** The four routes are real; the total is unknown,
because the Antifailure control plane records no per request telemetry. Checked
on 2026-09-07 against both Log Analytics workspaces: `AzureDiagnostics` carries
`PostgreSQLLogs` and nothing else, and `ContainerAppConsoleLogs_CL` carries
lifecycle lines. There is no access log and no trace export to record a profile
from. The report now says `unmeasured` with that reason instead of
`reproduced`, which is the whole point of the dimension.

Run `af traffic record` against your own export and the table is yours.
