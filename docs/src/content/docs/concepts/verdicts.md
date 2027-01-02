---
title: Verdicts
description: The six answers a run can give, which of them fail the check, and how to change that.
sidebar:
  order: 18
---

Every run ends in one word. Six are possible, and only one of them fails the
check.

| Verdict | Means | Exit code |
| --- | --- | --- |
| `pass` | Everything asked, nothing found. | 0 |
| `warn` | Something is worth a look and does not stop the merge. | 0 |
| `flaky` | A workflow passed only sometimes. | 0 |
| `blocked` | The runner or the environment could not evaluate something. | 9 for missing required setup under the default policy |
| `unverified` | A workflow ran and proved nothing either way. | 9 for missing required setup under the default policy |
| `fail` | A workflow failed, an invariant did not hold, or a finding your policy puts at `fail`. | non zero |

When more than one applies, the run reports the worst: `fail`, then `flaky`,
then `warn`, then `blocked`, then `unverified`. Whichever word wins, the
comment lists every finding worst first, so nothing is hidden by the order.

A required load experiment that did not complete is `blocked`, even if another
check produced a warning or intermittent result. A real failure still wins.
Completed workflows do not stand in for load that sent no requests or could
not measure its required baseline.

An incomplete configured exploration is the same exception: it reports
`blocked` before warnings or flaky workflows, while a real failure still takes
priority.

## Blocked is not a failure

When a workflow declares `expect`, a missing tool or an incomplete environment
can prevent the runner from checking that expectation. With the default
`policy.workflows_unverified: fail`, both `af test` and `af ci` exit 9 in
that case. For example, a terminal task can pass while two iOS tasks are
blocked because the machine lacks Xcode. The report keeps the terminal result
and marks the run incomplete. A proven application failure still exits 8.

If a required task uses a response invented by a model, the task stays
`unverified` and the run also exits 9. Supply a mock fixture and run it again.

For a mixed run, `warn` or `ignore` makes these gaps advisory. An optional
view or a task without expectations can still be skipped beside a passing task
without changing the exit code.

## A whole run that verified nothing is a failure

The rule above is about one workflow. It is not about all of them.

If every workflow came back `blocked` or `unverified`, or the manifest declares
no workflows at all, the run did not decline to blame your application. It never
looked at it, and a check that exits zero there has told your pipeline the
application was examined and found fine. Those are different claims and only the
first one is true.

So `af test` and `af ci` exit `9` when no workflow reached a verdict, which is a
different code from the `8` a real failure exits with. A pipeline reading the
number can tell "your change broke something" from "nothing was tested", and the
two want opposite responses: the first is evidence, the second means the setup
needs fixing before there is any.

A run that was stopped before it started exits `9` too: a pull request from a
fork that still needs the `antifailure:allow` label, a pull request event that
could not be read, and a repository with no `antifailure.yaml` that one could
not be drafted for. The one exception is `fork_policy: never`, which exits `0`
because the owner chose not to check forks. Such a pull request is
[not protected](/docs/guides/github#where-it-is-enforced).

Individual verdicts remain visible, including passes beside blocked tasks.

If your project has no workflows yet, say so rather than being told:

```yaml
policy:
  workflows_unverified: warn
```

That reports the fact and exits zero, and the choice is in the manifest where
somebody can see it, rather than being a silence nobody chose.

## A warning does not stop the merge

`warn` is the middle level: something is worth a look, and not worth blocking a
merge over. A migration that rewrites a table of four hundred rows
is worth a line in the comment and is not worth stopping a release for.

A task can pass although a page on its way answered with HTTP 500 or above. The report
then names the page and asks you to look, because only you know whether the task was
meant to meet that error. A page a task ends on is different: with such an answer the
task fails.

The report lists a page problem under **Older problems** when the same check
finds it on that page on the target branch too. It does not count as a warning
or affect the verdict.

This change is not always the cause of a warning. A page can move only now and then, or
the target branch could not be asked about it. The warning then says how often it showed
on each side, or why nobody could compare it.

Which findings warn and which fail is yours to set. Nothing about the split is
hardcoded.

## The policy block

```yaml
policy:
  migration_lock:
    warn_ms: 500
    fail_ms: 2000
  migration_failed: fail
  migration_rewrite: warn
  migration_lint: warn
  plan_regression: warn
  query_regression: warn
  load_regression: warn
  egress_surprise: fail
  masking: fail
  cleanup: fail
  review: warn
```

That block is the default written out, so a project that says nothing about
policy gets exactly this. Every key takes `ignore`, `warn` or `fail`.
`ignore` drops the finding entirely: it is not reported and it does not reach
the verdict.

| Key | The finding |
| --- | --- |
| `migration_lock` | How long a migration held locks on one table. Both figures are milliseconds, compared against a sampled lower bound, so a run that breaches one really did hold locks on the table at least that long. The time covers every lock on it together, and the finding names the strongest, which may have been held for less. The time can be short, for each transaction by about 50 milliseconds plus the time one look at the locks takes. So a lock just over a limit can read as just under it, and many short ones can add up to 0. A lock that no two looks saw has no time and does not reach a limit above 0. `fail_ms` must not be below `warn_ms`. |
| `migration_failed` | The migrations did not apply or the [record comparison](/docs/concepts/insights) found fewer records or fewer filled values in a column. |
| `migration_rewrite` | Postgres reported rewriting a table, which copies every row under a lock nothing can read through. |
| `migration_lint` | Any of the eighteen migration lint rules. The finding names the rule it broke. |
| `plan_regression` | A query plan got worse in one of three plan regressions: a table is now read end to end, an index is no longer used, or the planner's estimate grew. |
| `query_regression` | A statement runs more often, or slower, than the saved baseline did. Without a saved baseline, `af ci` compares how often it runs on the base branch. |
| `load_regression` | A threshold from the `load` block was exceeded. |
| `egress_surprise` | The app copy tried to reach a host the manifest does not mention. The request was refused either way; this decides whether the attempt stops the merge. A host that the base branch calls in the same way only gives a warning. It still counts when your change also edits `antifailure.yaml`, when it is an address and not a name, or when a service runs a published image without `external: true`. Names that are reserved for tests, such as `shop.test` and `example.com`, are listed and never count. |
| `masking` | The environment's own branch read back with something in it that still parses as real data. |
| `cleanup` | Teardown left a resource behind. |
| `review` | The static code reviewer read the lines the change adds and removes and flagged a correctness defect. It defaults to `warn` because the reviewer is model backed and its findings are probabilistic, and it runs only when a model key is configured. |

A migration that rewrites a table or sets no `lock_timeout` gives no warning when
the copy showed that it is quick. That needs a complete copy of your source
database, a count of the rows in every table it locked, and locks held for less
than half of the lower limit in `migration_lock`. With the default limits that is
250 milliseconds. The report then lists the statement with its time. A copy that
a `seed` command filled, or that holds only part of the rows, proves nothing about
production, so the warning stays. A large table without a `lock_timeout` keeps its
warning too. If you set `migration_rewrite` or `migration_lint` yourself, your
level always applies.

A level this file does not list is refused when the manifest is read, rather
than quietly treated as the weakest one. A manifest that said `block` and
warned instead would only be found out by a merge that should not have
happened.

Run `af explain` to see the thresholds and the failing classes your manifest
resolves to.

## Exit codes

`af ci` exits zero for every verdict except `fail`, and for a run in which no
workflow reached a verdict. When it does exit non zero, the code names why:

| Code | What failed |
| --- | --- |
| `6` | An unknown destination, with `egress_surprise` at `fail`. |
| `7` | The branch read back with data that still parses as real. |
| `8` | A workflow, an invariant, a migration finding, or a load threshold. |
| `9` | Nothing about the application was tested: no workflow reached a verdict, or the run was stopped before it started. |
| `10` | Teardown left resources behind. The journal remembers them; `af down` finishes the job. |

The full list of exit codes is in the [error reference](/docs/reference/errors).

## Verdicts on one workflow

The six words above are the answer for a whole run. One workflow has five of
its own, from the runner: `pass`, `fail`, `flaky`, `blocked` and `unverified`.
There is no per workflow `warn`, because an agent either carried the workflow
through or it did not.
