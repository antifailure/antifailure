---
title: Security checks
description: How Antifailure routes security check families at exactly what a change touched, and the boundary every finding respects.
sidebar:
  order: 19
---

A security check is an ordinary finding in a new namespace. It rehearses the
change against the sanitized twin the rest of the product already builds, and folds
what it finds into the same verdict, exit code and pull request comment every other
check uses. There is no second pipeline and no second report.

## What a finding carries, and what it never does

A security finding is a `report.Finding`: a rule, a level, a one line title, a
bounded description, a fix, and a location. The rule is the stable name you
grep for and the manifest key that decides what the finding does, both at once,
so `security.authz.idor` is what a report shows, what the manifest configures,
and what a coding agent reads back.

It never carries the value that proved it. The offending request body, the
leaked row, the response and the screenshot stay inside the copy of production
the run drove; the finding reports the location and a bounded, neutralized
description and nothing else. That boundary is the product: these findings come
from real data, so the one place a value must not travel is out of the run.

## Planted values, and who may read them

An object under `security.access.objects` can hold a planted value, the
`canary`. A page or a response that carries one is reported.

Personal data read in a goal of its own declared owner is not reported, if the
same run showed that nobody else gets it. The access check asked for that object
as every persona and as nobody: the owner got it, and everybody else was refused
with a 401, 403 or 404. One exploration also ran as a persona with `login: none`.
With any other answer, or none, the finding stays. A planted secret is always
reported, whoever reads it.

This check sees a leak only where another account or a stranger looked. A value
that somebody else gets on a page nobody tried, or only after an unusual step, is
not reported.

## Routing, so a check runs where the change is

One check runs whatever changed: every run reads the files in the repository for
[leaked keys](/docs/concepts/leaked-keys). It needs no environment, so it also
reports on a run whose environment did not start.

A docs only or test only change routes none of the other security families,
exactly as it routes no workflow today, which is what keeps the check fast. A change to a route runs
the families that read a route; a change to a guard, a policy or a migration
runs the families that read who may do what.

The diff decides which families run. Some of them then test only what changed. Others
look at everything the run reached: the injection checks try every route the
exploration found. The report does not list which parts were chosen or why.

A change to who may do what is its own surface, `auth`, and it is deliberately
broad: authentication and authorization middleware, route guards, the
organisation policy package, the entitlement catalogue and licence gating all route
there. A control is as often evaded by an
absent rule as by a wrong one, so a change anywhere near the security edge is
treated as a security change rather than as ordinary code.

## Configuring what a finding does

Put security keys in the `security` map inside `policy`, with the full name of the
rule. Each takes `fail`, `warn` or `ignore`:

```yaml
policy:
  security:
    security.authz.idor: fail
```

A finding at `fail` stops the merge, one at `warn` is reported and the check
still passes, and one at `ignore` is dropped. A level the manifest does not
recognise is refused rather than quietly coerced, the same way every other
policy value is, so a manifest that says `block` is told `block` is not a level
rather than silently warning.

## Exit codes

A security finding that is the worst failure decides the process exit, so a
script reading only the exit knows which kind of problem it hit. A family that
proved the running application is insecure by exercising it exits with the
verification code; a family that refused a change on policy or configuration
grounds, without exercising a runtime hole, exits with the policy denial code.
The catalog carries both, and the rule's own key decides which one applies.

## Reading findings from a coding agent

The `read_security_findings` tool returns the security findings of a stored run,
grouped by family and filterable by level and location. Today those are only the
database security findings of a migration rehearsal. The other families run in
`af ci`, and their findings are in its report.
It returns the rule, the level, the title, the bounded description, the fix and
the location, and never a value, so the loop is read a finding, read its fix
and its location, change the code, re-run the rehearsal, and read again.
