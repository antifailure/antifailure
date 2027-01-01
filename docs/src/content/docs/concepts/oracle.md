---
title: Compare with the last version
description: Send the same requests to your change and to the version it replaces, and see every difference.
sidebar:
  order: 17
---

`af oracle` runs your change beside the version it replaces. Both start from the
same masked copy and get the same requests. You then see every difference in what they
returned and what they wrote to the database. Use it to catch a field that
disappeared or a row that is no longer written, even when no test covers it.

```
af oracle
af oracle --baseline v2.4.0
af oracle --keep --report oracle.md
```

If your environment is already running, run `af down` first. It keeps the rows that
earlier tests wrote, and those show up as differences.

| Flag | What it does |
| --- | --- |
| `--baseline` | Replaces `base_ref` for one run. |
| `--fail-on` | The lowest severity that fails the command: `none`, `minor`, `major` or `critical`. |
| `--keep` | Leave the old version's environment running. |
| `--report` | Also write the report to this file. |

Your change's environment stays running afterwards. The old version's is deleted
unless you pass `--keep`.

## Set it up

List the requests to send. They go out one at a time, first to the old version and
then to yours:

```yaml
oracle:
  probes:
    - name: list-customers
      method: GET
      path: /customers
    - name: place-an-order
      method: POST
      path: /orders
      headers:
        content-type: application/json
      body: '{"customer_id": 1, "total_cents": 2599}'
```

The comparison only runs when `antifailure.yaml` has an `oracle` block. These are
all the settings, with their defaults except where a value is an example:

```yaml
oracle:
  enabled: true
  baseline: merge_base        # or ref
  base_ref: origin/main       # example
  fail_on: critical           # none, minor, major, or critical
  compare_timestamps: false   # true compares timestamp strings exactly
  compare_uuids: false        # true compares UUIDs exactly
  probes:
    - name: list-customers
      path: /customers
  ignore:
    headers: []
    fields: []
  database:
    enabled: true
    tables: []                # empty compares every table
    exclude: []
    max_rows: 10000
```

With `enabled: false`, `af oracle` says it is off and exits with code 0.

### Choose the version to compare with

| `baseline` | Compares with | Answers |
| --- | --- | --- |
| `merge_base` | The commit your branch started from. | What does this branch change? |
| `ref` | The branch, tag or commit in `base_ref`. | What changes when this ships? |

With no `base_ref`, it tries `origin/HEAD`, `origin/main`, `origin/master`, `main`
and `master`, and the report says which it used. To compare with what is deployed, set
`baseline: ref` and pass the commit from your pipeline. With `merge_base`, the flag only
changes which commit your branch is measured from:

```
af oracle --baseline "$DEPLOYED_SHA"
```

Only the code comes from the old version. Settings, network rules, test users and
secrets all come from your change's `antifailure.yaml`.

## What is compared

| | |
| --- | --- |
| Status code | Exactly. |
| Response headers | All except a short default list, which the report prints. The report shows where an address leads, and of any other header only that it changed. |
| JSON bodies | Field by field. The order of keys does not matter. |
| Other bodies | By content. The report says where they first differ. |
| Database rows | Every table, matched on the primary key, column by column. |
| Table structure | Columns added, dropped or retyped. |

It does not compare events, outside calls, traces, query plans or speed. For speed,
use [`af load compare`](/docs/concepts/load).

### Differences that are ignored

| Value | What happens |
| --- | --- |
| Timestamps | Equal if they are within one hour. `compare_timestamps: true` compares them exactly. |
| UUIDs | Two UUIDs are equal. `compare_uuids: true` compares them exactly. |
| Decimal numbers | Equal within a relative difference of 1e-9. |
| Headers | `Set-Cookie`, `ETag`, `Date`, `X-Request-Id` and ten others are skipped. |

Everything else is compared exactly. That includes ids from a sequence, times stored
as numbers, and random tokens. The report lists everything it skipped.

### Ignore a field

```yaml
oracle:
  ignore:
    headers: [x-served-by]
    fields:
      - $.payment_intent
      - $.orders[*].reference
      - $..updated_at
```

`$.field` is one field, `$.list[0]` is one element, `$.list[*]` is every element,
and `$.object.*` is every field of an object. `$..name` is that name at any depth.
A path applies to response bodies and to database columns, where it is `$.<column>`.
You can copy paths from the report. A path that does not parse is refused.

## Severity

`oracle.fail_on` decides which findings fail the command. The default is `critical`.

| Severity | Findings |
| --- | --- |
| Critical | A request your change did not answer. A status that became an error. A row your change did not write. JSON that no longer parses. |
| Major | Another status in the same class. A missing field. A changed JSON type. A shorter list. A changed media type. A changed row. A missing table or column. A changed column type. |
| Minor | A new field, row, column or table. A changed value. A reordered list. A changed header. An error that became a success. |

## How rows are matched

Antifailure reads each database before and after the requests. Each finding says
whether migrations or requests caused it.

- **No primary key:** whole rows are compared, so an update shows as one row removed
  and one added.
- **Test users:** each side creates its own, so their rows are matched by email,
  phone or a linked UUID. Integer keys are not followed.
- **Hashes and salts:** these differ on every run and are reported. The report
  suggests the entry to ignore, such as `$.password_hash`. That entry applies to
  every table and response with the name, so check it first.
- **Large tables:** a table with more rows than `max_rows` is not compared, and the
  report says so.

## Limits

- A row inserted and deleted in the same request is not seen.
- A background worker that writes at its own pace causes false differences. Exclude
  its tables.
- HTML pages often differ in a token. Send requests to endpoints that return JSON.
- If your change adds a service, the old version cannot build it and the comparison
  stops.
- It needs a second environment, so it takes more time and memory.

Related: [masked copies](/docs/concepts/goldens), [load testing](/docs/concepts/load),
[verdicts](/docs/concepts/verdicts).
