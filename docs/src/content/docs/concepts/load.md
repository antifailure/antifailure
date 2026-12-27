---
title: Load testing
description: Send traffic shaped like production to your change, and see which routes got slower or started to fail.
sidebar:
  order: 12
---

A preview with one person clicking through it hides slow routes. Load testing sends
your change the same mix of requests that production gets, at a rate you choose. It
then reports each route's speed and errors. `af load run` fails if they pass your limits.
`af ci` only warns, unless you set `policy.load_regression: fail`.

```sh
af load smoke     # a 10 second burst, to check that the app answers
af load run       # the full mix
af load scenario  # a journey you wrote
af load compare   # the same traffic against your base branch too
af load sql       # queries sent straight to the database
```

Load only goes to an environment that Antifailure created. You cannot point it at
another address.

## The short test

On web projects, `af ci` and a full `af test` try up to four pages after all
other checks. The test sends two requests at the same time. It uses only
GET and cookies from the last attempt of a workflow. It skips sign-in pages,
links with a query and common actions such as signing out. Put any other
GET that changes data in `unsafe_routes`.

If the workflow ran on both copies, each gets the same requests. The first
four rounds measure normal variation. Of the next ten rounds, a page needs
six that finished on both copies. The total includes calibration. Only successful
requests contribute to the times. Without a base reading it says "not compared".

The test compares p95 times from at least six pairs with no failed requests.
The report lists how many pairs it left out. A slowdown must hold in
every such pair and clear twice the variation, 10 milliseconds and 25 percent.
An error finding needs two failures and a rise of five percentage points
in the failure rate. Higher limits still apply.

A redirect, rate limit or access refusal stops that page. Six good pairs
still count if a later request fails. The test needs 90 seconds left and
uses at most 45. A run that injects faults skips it, because they hit only the
new copy. Windows skips it because it cannot capture the session.

Set `load.enabled: false` to turn it off. Set `load.enabled: true` to use
the full test described below instead. Only the full test can run alongside
the agents.

## Settings

```yaml
load:
  enabled: true
  source: otel
  source_config:
    path: traffic/production.otlp.json
  scale: 0.05
  duration: 5m
  safe_routes: ["GET /**", "POST /api/search"]
  unsafe_routes: ["POST /api/payments/**", "DELETE /**"]
  thresholds:
    p95_increase: 0.25
    error_rate: 0.01
```

| Setting | Default | What it does |
| --- | --- | --- |
| `enabled` | short test on web projects | Choose the full test with `true` or skip both with `false`. `af ci --load` forces the full test. |
| `source` | `none` | Where the mix of requests comes from. |
| `scale` | `0.05` | The fraction of production's request rate to send, from 0.001 to 1. |
| `duration` | `2m` | How long to run, up to 15 minutes. |
| `safe_routes` | every `GET` route | The routes that may be called. |
| `unsafe_routes` | none | Routes that are never called, even if they also match `safe_routes`. |
| `during_agents` | `false` | Run load while the agents test the app. |
| `thresholds.p95_increase` | `0.25` with `otel` | How much slower than production a route may be. |
| `thresholds.error_rate` | `0.01` | The share of requests that may fail. |

Requests arrive in clumps, as real traffic does. Redirects are not followed.

## Choose which routes may be called

**Only routes that match `safe_routes` are sent.** Everything else is refused, so a
test does not submit a payment or delete a record by surprise. If you set none, every
`GET` route may be sent, so set the list if a `GET` in your app changes data.

**A route with an id in its path is requested with the placeholder.** Traffic from
`/users/42` becomes a request for `/users/{id}`, which your app will usually answer with a
404. With real traffic a 404 does not count as an error. To test such a route, write a
scenario with a real path.

`*` matches one part of a path and `**` matches the rest. This matters most in
`unsafe_routes`: `DELETE /*` blocks `DELETE /orders` but not `DELETE /orders/42`. Use
`DELETE /**`.

## Use your real traffic mix

| `source` | What it reads |
| --- | --- |
| `otel` | An OpenTelemetry trace export in OTLP/JSON, at `source_config.path`. |
| `access_log` | A combined format access log, at `source_config.path`. |
| `none` | No file. Sends each exact `GET` or `HEAD` route in `safe_routes` equally, or `/` if there is none. |

Files are read from your repository, so no credentials are needed.

**OpenTelemetry.** Point it at what the collector's file exporter wrote. One document,
or one per line, both work, and a line that does not parse is skipped. Only requests
your app received are used. The export also carries production's p95 for each route,
which is the time that 95 percent of requests beat. A route seen fewer than 20 times
has no p95.

**Access logs.** These have no durations, so `p95_increase` needs a traffic profile,
described below. The request rate comes from the timestamps. If none can be read, the
report says the rate was assumed.

**None.** This sends five requests a second, before `scale`. `af load run` and `af ci` pick
routes at random and can miss some. `af load smoke` sends every route at least once, can run up to 30 seconds past its duration to do that, and sends at
most 200 of these extra requests. Any route it did not reach is listed. Here a 4xx answer
counts as an error. With real traffic it does not.

If no route is left to send, the result is inconclusive and does not pass.

### Record a traffic profile

A profile shows how much of production your test covers. Make one from a trace export or
an access log, and commit it:

```
af traffic record --from telemetry/traces.json
af traffic show
```

```yaml
load:
  traffic:
    profile: .antifailure/traffic.json
    max_age: 336h
```

`af traffic show` lists production's routes, busiest first, and marks the ones your test
sends. It prints `safe_routes` lines for the rest. Check that each is safe before you add
it.

| It records | From a trace export | From an access log |
| --- | --- | --- |
| Requests per route | yes | yes |
| The request rate | yes | yes |
| Production's p95 per route | yes | no |
| Peak concurrency | yes | no |

The file holds routes and numbers. It has no bodies, headers, query strings or ids:
`/users/42` becomes `/users/{id}`. A profile older than `max_age` is refused, and the
default is 14 days.

## Limits that fail the run

```
AF-LOD-011 The load test went over 2 of the limits in antifailure.yaml.
```

`p95_increase: 0.25` fails a route that is more than 25 percent slower than production.
It needs production's p95 for that route, from an `otel` source or a traffic profile.
Without either, the setting is refused. If no route had a p95 to compare with, the run
exits with an error:

```
AF-LOD-016 The p95_increase limit could not be checked: no baseline for any of
the 4 routes the run sent, so nothing was compared.
```

Use a longer export to fix that. `error_rate` works with every source.

These limits compare with production. To compare with your base branch, use
`af load compare`.

## Write a scenario

A scenario is a list of requests, such as opening a page and submitting twice. Each one
starts after the `think_ms` of the one before it and does not wait for its answer. Requests
with no `think_ms` between them start together:

```yaml
scenario: impatient_upgrade
description: A returning customer opens billing and resubmits when it feels slow.
ramp_ms: 500
steps:
  - request: GET /settings/billing
    think_ms: 400
    jitter_ms: 200
  - request: GET /api/subscriptions
  - parallel:
      - request: GET /api/subscriptions
        after_ms: 300
      - request: GET /settings/billing
        after_ms: 450
assertions:
  - name: every_request_answered
    every_request_succeeded: true
  - name: billing_stayed_fast
    step: GET /settings/billing
    p95_below_ms: 800
```

Add it to `antifailure.yaml`, then run `af load scenario`:

```yaml
load:
  enabled: true
  safe_routes: ["GET /**"]
  scenarios:
    - path: scenarios/impatient_upgrade.yaml
      sessions: 50
      iterations: 4
    - path: scenarios/checkout_browse.yaml
      sessions: 10
      start_after: 30s
```

| Setting | Default | What it does |
| --- | --- | --- |
| `sessions` | `1` | How many sessions run at once, up to 1,000. They start within `ramp_ms`. |
| `iterations` | `1` | How often each session repeats the journey, up to 1,000. |
| `start_after` | none | How long to wait before it starts. |

Each assertion uses one of these, for the whole scenario or for the request named in
`step`. `status_in` always needs a `step`:

| Assertion | Holds when |
| --- | --- |
| `every_request_succeeded` | No connection error and no status of 400 or above. |
| `p95_below_ms` | The p95 is under this number. |
| `error_rate_below` | The share of failed requests is under this fraction. |
| `status_in` | Every response has one of these status codes. |

| Result | Means |
| --- | --- |
| `pass` | Every assertion held. |
| `fail` | An assertion did not hold (`AF-LOD-014`). |
| `blocked` | It did not run, because a route is not in `safe_routes` (`AF-LOD-015`). |
| `unverified` | It ran, but nothing could be measured or it has no assertions. |

If any route in a scenario is not safe, none of it runs. `af ci` does not run scenarios.
`af load scenario` exits with an error for `fail`, for `blocked`, and for an assertion that
could not be measured.

## Compare two builds

`af load compare` answers "did my change make it slower?" It starts a second environment
from your base branch. Both use the same data and get the same requests.

```yaml
load:
  enabled: true
  source: otel
  source_config:
    path: telemetry/traces.json
  safe_routes:
    - GET /orders
  comparison:
    enabled: true
    baseline: merge_base
    thresholds:
      # Examples. Neither has a default. Measure your noise first, below.
      p95_increase: 0.6
      throughput_drop: 0.3
```

```
  route            base p95  this build p95  change   moved             can see
  GET /accounts    44        61              +38.6%   worse             19%
  GET /health      4         9               +125.0%  too close to say  240%
```

`can see` is the smallest change this run could detect on that route. A smaller change
reads `too close to say`.

| Limit | What it fails |
| --- | --- |
| `p95_increase` | A route this much slower than on the base branch. |
| `throughput_drop` | A build that serves this much less. `0.1` is a tenth fewer requests per second. |
| `error_rate_increase` | A rise in the error rate, in points. `0.01` is from one percent to two. |

`p95_increase` is only judged when the run can tell. If it cannot, the result is
unverified and the command exits with an error. The other two limits are always judged, so
set them well above your noise. A route served by one side only cannot be compared. If
nothing could be judged, you get `AF-LOD-024`.

Each side gets a 5 second warm up that is thrown away, then 16 rounds in turn. Change
these with `--warmup` and `--rounds`. The base environment is deleted afterwards unless
you pass `--keep`.

`baseline: ref` with `base_ref` compares with a branch, tag or commit. `--baseline` replaces
`base_ref` for one run. With the default `merge_base`, it compares with the commit where your
branch left that revision.

### Measure your noise first

The same code never measures exactly the same twice. On one busy laptop, with each side
measured once, identical code differed by up to 52 percent over 2 seconds and 36 percent
over 30 seconds. Find your own number with a branch that changes nothing:

```
git switch -c noise-floor origin/main
git commit --allow-empty -m "measure noise"
af load compare --baseline origin/main --duration 30s
```

Run it five times. Set `p95_increase` above the largest p95 change you see. To detect
smaller changes, use a longer `--duration`, more rounds or a quieter machine.

### Compare databases

- `af load compare --sql` compares the [database load test](/docs/concepts/sql-workloads)
  and needs a `load.sql` block.
- `--image` and `--baseline-image` compare two
  [database builds](/docs/concepts/sql-workloads#comparing-two-database-builds) with the
  same app. `AF-DB-044` means one build could not open the other's data.

This measures speed only. To compare what each version returned and stored, use
[`af oracle`](/docs/concepts/oracle).

## Load while the agents run

`af ci` normally sends load after the agents finish. Set `load.during_agents: true`, or
pass `--load-during-agents`, to run both at once. The same limits apply, the report says
so, and the database checks then include the queries that load made.

If a load run in `af ci` ends without a result, the whole run cannot pass.

Related: [database load tests](/docs/concepts/sql-workloads),
[migration and query checks](/docs/concepts/insights),
[scheduling](/docs/concepts/scheduling).
