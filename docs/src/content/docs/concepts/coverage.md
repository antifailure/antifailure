---
title: Route coverage
description: How many of an application's routes a run reached, what counts as reaching one, and what the number does not say.
sidebar:
  order: 20
---

`af coverage` says how many of the routes the source declares a run reached. It
is taken from the code and the manifest, never from a list typed by hand, and it
is shown on every `af ci` and `af test` run.

```
af coverage
af coverage --refresh
af coverage -o json
```

## What is counted

The inventory is every route a detector can read from the project: pages, API
handlers, and the crons the manifest declares. Next.js App Router and Pages
Router projects and OpenAPI documents are read today. A framework with no
detector is not in the inventory at all, and the report says so.

A route is exercised when something the run actually did reached it:

- a workflow's browser navigated to a page or sent a request to a handler,
- an exploration visited a page or sent a request,
- a load run sent at least one request to the route,
- a platform cron fired its route with `af cron run`.

A workflow's `start_path` is not one of those. It points a workflow at where it
begins, so the route it names is marked as targeted, which is shown separately
from exercised. A workflow may or may not get anywhere from its start path.

## Projects with more than one web service

Workflows, explorations and the load run open one web service, the first one in
`antifailure.yaml`. If that service has no address, the run says so and does not open
another in its place. The [interface inspection](/docs/concepts/interface) opens every web
service the change can reach, and what it opens is not counted here.

Each route belongs to the web service that serves it. That is read from the
service's `path` and from what its Dockerfile copies, and there is nothing to
configure. Two services that each have a `/pricing` have two routes.

The share is counted over the routes they can reach:

- the routes of that first service,
- the routes that cannot be tied to one service, whose folders the report names,
- every cron, wherever it is declared.

The routes of another web service are not in the share. The report says how many
there are and which service they belong to.

A project with two or more web services can see its share change with this. It
used to count the pages of all of them, so it can rise now. It used to count a
visit for whichever service had a page with that path, so it can also fall. If you
set `min_ratio`, run `af coverage --refresh` and choose it from the share that
prints. A project with one web service sees no change.

## What the number does not say

The report says how many routes were reached out of the routes the source
declares. It does not say those routes were tested well. A route can be reached
by a single request that checks nothing about its answer, and a route no
detector can see is not in the total at all. Read the number as the reach of
the run, not as the quality of the tests.

Nothing fails a check on coverage unless the manifest asks for it. The policy
block sets a minimum share of routes and what happens below it:

```yaml
policy:
  coverage:
    level: warn
    min_ratio: 0.8
```

With no `min_ratio` the section is shown and nothing is raised. With one, and no route
found in the service the workflows open, there is no share to compare, so the report
says that it could not tell if the change is ready to merge.

## Production traffic

When a committed traffic profile is fresh, untouched routes are listed busiest
first, so the route production uses most and nothing reaches is the first thing
to read. A profile past its maximum age is refused, and the report says why. A
stale mix is not used to order anything.

## Where the report lives

Each run stores its report and the observations behind it in
`.antifailure/coverage.json`, so `af coverage` can print the last one without
running anything. `--refresh` recomputes it against the source and manifest as
they are now, which is how an edit or a manual `af cron run` reaches the
report without another full run.

## Draft what is missing

`af coverage --draft` drafts a workflow for each group of page routes the last run
did not reach. `af init` does the same at the start: beside the one to three
templated workflows, it adds up to five stubs for the page groups it finds, tagged `draft`.

A group is the first static segment of a page's path. `/pricing` and
`/pricing/faq` are one group, `/` is the group `home`, and the stub opens the
shortest static page of its group and names the others. The stubs are printed
as a YAML list under a header and written to `.antifailure/coverage-drafts.yaml`,
which is replaced each time. `antifailure.yaml` is never changed by the command.
A person copies a stub in after they have written its `expect` list.

The limits are part of the feature:

- A stub is a starting point for a person. It has no `expect`, so it cannot pass.
  Once it is in `antifailure.yaml`, `af test` does run it. The result is
  `unverified`, or a failure if the page answers with an error. The stubs `af init`
  writes are already in that file, so write their `expect` or delete them.
- A group that has only dynamic pages, such as `/posts/[id]`, is not drafted,
  because the page cannot be opened without an example id. The report names the
  pages so a workflow can be written by hand.
- A group is reported as covered when a workflow already starts at the page the
  stub would open. A workflow with the same name is never overwritten or duplicated.
- A page behind sign in is recognized only when a Next.js `middleware` file
  declares it in its `matcher`. A matcher that covers almost every path gives
  no list of protected pages, and the output says so. A stub for a page under a
  protected prefix gets the `member` persona, or the first one declared when there is
  no `member`; the others get the persona every
  workflow without one gets.
