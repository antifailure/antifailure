---
title: Scheduling
description: How runs are ordered when there is more work than capacity.
sidebar:
  order: 15
---

A busy repository asks for more environments than there is capacity for. The
scheduler decides what runs now and what waits.

```
AF-SCH-002 Your organization is at its limit of 10 environments at once. This
run is number 3 in the queue.
  Next: It will start by itself. To start sooner, remove an environment you
        no longer need.
```

Position 3 is the useful part. A queue with no position is indistinguishable
from a hang.

## Fair sharing

Capacity is shared between repositories in rounds rather than first come first
served. A repository that opens twenty pull requests in a minute does not take
the whole pool: each repository gets a turn, and one busy project cannot starve
a quiet one.

## Ageing

Fair sharing alone can leave a run waiting indefinitely if new higher priority
work keeps arriving. Every run gains priority with time, and once it has waited
long enough it is promoted ahead of newer work.

The promotion is deliberately one lane at a time rather than to the front. A
run that jumped straight to the top after a delay would make the queue lurch,
and a starvation fix that causes its own unfairness is not a fix.

There is a test for this that runs with ageing disabled as a negative control,
because a starvation test that passes with the mechanism switched off is a test
that was never about the mechanism.

## Priority

Work has three priorities: interactive for pull requests, then scheduled, then batch
for load runs. A newer run on a branch replaces an older one that is still waiting.
Drafts are not treated differently.

## Capacity

`af env list` shows what is held. Tearing down environments for merged pull
requests is the fastest way to shorten a queue, and
`af env prune` lists everything older than a day and removes nothing, and
`af env prune --yes` removes what it listed.

## What runs today, and what is waiting for a queue

Worth being blunt about, because the sections above describe a scheduler and
only one half of it is reachable from a command line.

**Placement runs.** `af up` calls the scheduler to choose which declared target
an environment goes to, and an unsatisfiable requirement is refused by name. See
[multiple runtimes](/docs/enterprise/runtimes).

**Fair sharing, ageing, priority and queue positions are implemented and
tested, and nothing feeds them a queue yet.** A command line has one run, so the
round is a round of one, ageing has nothing to promote past, and the limit is
never reached. Those parts start deciding when a control plane dispatches
batches rather than a person running a command, and `AF-SCH-002` above is
reserved for that day rather than produced today.

They are described here rather than left out because they are the reason the
decision is a call into one function instead of a loop written at the call site:
the placement a person sees on a laptop is made by the code that will make it in
a cluster, rather than by a second implementation that agrees until it does not.

Related: [provider limits](/docs/providers/limits), [the journal](/docs/concepts/journal), [multiple runtimes](/docs/enterprise/runtimes).
