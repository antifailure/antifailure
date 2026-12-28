---
title: Testing a background worker
description: A web request that hands work to a worker, and an invariant that waits for the worker to finish it.
sidebar:
  order: 32
---

A web request often does not finish the work it starts. It writes a job to a
table and returns, and a worker picks the job up a moment later. A workflow that
checks the page right after the request sees a page that is correct. The data
is not finished yet, and that is the part that can be wrong.

This guide builds a small system of that shape and tests it end to end. The
worker is a process the environment runs, so the test exercises the real
claim-and-finish loop, not a copy of it.

## The manifest

The API serves a form at `/jobs/new` and accepts the submission at `POST /jobs`,
which inserts a row with status `queued`. The worker claims queued rows, does
the work and writes the result. The `database` block gives both services a
`DATABASE_URL` for the branch.

```yaml
version: 1
name: jobs-demo

services:
  - name: api
    kind: web
    path: api
    port: 8000
    health_path: /health
    command: python app.py
    migrate: "python migrate.py"

  - name: worker
    kind: worker
    path: worker
    command: python worker.py
    depends_on: [api]

database:
  provider: docker
  version: 17

personas:
  - name: visitor
    email: visitor@example.test
    role: customer
    login: none

workflows:
  - name: submit-job
    description: >
      As the visitor, open the job form, type a value and submit it. The page
      should confirm that the job was queued.
    persona: visitor
    start_path: /jobs/new
    expect:
      - "Job queued"

invariants:
  - name: every-job-finishes
    description: Every queued job has a result within a minute.
    sql: SELECT id, status FROM jobs WHERE status <> 'done'
    wait: 1s
    timeout: 60s

  - name: finished-jobs-are-right
    description: A finished job holds the upper case of its payload.
    sql: SELECT id, payload, result FROM jobs WHERE status = 'done' AND result IS DISTINCT FROM upper(payload)
```

`migrate` runs once for the `api` service, against the branch. The worker
declares `depends_on: [api]`, so it starts after `api` and not beside it.

## The table and the worker

The migration creates the table. `payload` holds what the visitor typed, and
`result` is filled in by the worker:

```python
# migrate.py
import os

import psycopg

with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
    conn.execute("""
        CREATE TABLE IF NOT EXISTS jobs (
            id      bigserial PRIMARY KEY,
            payload text NOT NULL,
            status  text NOT NULL DEFAULT 'queued',
            result  text
        )
    """)
```

The worker claims one job in a transaction, marks it `running` and commits. It
does the work outside that transaction, then writes the result:

```python
# worker.py
import os
import time

import psycopg


def claim(conn):
    """Take one queued job, or return None when there is none.

    FOR UPDATE SKIP LOCKED is what lets several workers drain the same table:
    a row another worker has locked is passed over, not waited for. The status
    change is committed with the lock, so no other worker can claim it again.
    """
    with conn.transaction():
        row = conn.execute(
            "SELECT id, payload FROM jobs WHERE status = 'queued' "
            "ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED"
        ).fetchone()
        if row is None:
            return None
        conn.execute("UPDATE jobs SET status = 'running' WHERE id = %s", (row[0],))
        return row


def main():
    with psycopg.connect(os.environ["DATABASE_URL"]) as conn:
        while True:
            job = claim(conn)
            if job is None:
                time.sleep(0.5)
                continue
            job_id, payload = job
            result = payload.upper()
            with conn.transaction():
                conn.execute(
                    "UPDATE jobs SET status = 'done', result = %s WHERE id = %s",
                    (result, job_id),
                )


if __name__ == "__main__":
    main()
```

A worker that dies while it has a job leaves that row `running`. That is the
right outcome for this test, because the invariant below reports it.

## Why one check at the end is wrong here

Without `timeout`, the last word on an invariant is one check, made when the
workflows have returned. The `submit-job` workflow returns as soon as the page
says the job was queued. At that moment the worker may not have claimed the job
yet. A single check would find `queued` and report a violation on a system that
is working.

`timeout` makes the invariant eventual. The statement is asked every `wait`
until it returns no rows or `timeout` passes. The
[invariants guide](/docs/guides/invariants#waiting-for-a-background-worker)
describes the rules, including which errors are retried.

## What the report says when the worker is dead

Stop the worker and run the test. The `every-job-finishes` invariant keeps
returning the stuck row. After a minute it gives up:

```
  invariants
  fail  every-job-finishes           does not hold after 60s (61 checks)
      Every queued job has a result within a minute.
      | id  status
      | 17  queued
```

The row is the evidence. Its status says how far the job got, and its id finds
it in the table. The `(61 checks)` count shows that the invariant was asked at
every second, not once.

## Find out why

Read what the worker printed:

```
af logs worker
```

`af logs` shows every service's output, and `af logs worker` narrows it to the
worker. A traceback there is usually the answer. A worker that printed nothing
at all was probably never started, so check that its command is right.

## Check the result, not just the status

`every-job-finishes` proves that jobs finish. It does not prove that they finish
with the right answer. The second invariant in the manifest does that. It does
not wait, because a finished job is finished. It asks for finished rows whose
result is not the upper case of the payload. An empty result is the pass.

Break the worker on purpose, for example by writing `payload.lower()`, and run
the test. The report then names the rows with the wrong result:

```
  fail  finished-jobs-are-right      does not hold
      A finished job holds the upper case of its payload.
      | id  payload  result
      | 17  hello  hello
```

Each invariant tests one thing. Keep the wait on the one that needs it.

## When the worker needs a trigger from a check

Sometimes a test should make the worker do something a request cannot, such as
a one-shot drain command that empties the queue at a known point. A check can
run a command inside a running worker's container. Name the service with
`service`:

```yaml
checks:
  - name: drain-queue
    description: Run the worker's drain command inside the worker container.
    command: python
    args: ["drain.py"]
    service: worker
```

`service` must name a web or worker service. A cron service has no container
to run the command in. Running inside a container needs the local Docker
runtime, so the check is blocked anywhere else. The
[CLI or library guide](/docs/guides/cli-or-library) describes checks in full.

Related: [invariants](/docs/guides/invariants), [terminal workflows](/docs/guides/terminal),
[the manifest reference](/docs/reference/manifest).
